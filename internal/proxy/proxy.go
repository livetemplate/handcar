// Package proxy implements the reverse proxy that fronts the user's live
// local server in handcar's --external mode: it strips framing/CSP
// blockers from HTML navigations and injects a postMessage beacon so the
// handcar UI can iframe the page and track navigation, scroll, and
// annotation focus.
package proxy

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
)

// maxInjectableHTML caps how much of an HTML response we buffer to inject the
// beacon. Real pages are far smaller; anything larger is passed through
// untouched rather than held entirely in memory.
const maxInjectableHTML = 8 << 20 // 8 MiB

// proxyBeaconJS is injected into every proxied HTML page. It runs *inside* the
// proxied (cross-origin) iframe and reports navigation + scroll up to the
// parent handcar UI via postMessage. It is a beacon, not a UI — no DOM, no
// styles, no deps — so it can't collide with the proxied app. The parent side
// validates event.origin before trusting a message (see the client bridge).
//
// Proven in the Phase 0 spike against a live Vite dev server: load + pushState
// + popstate fire `nav`; throttled scroll and resize fire `scroll` with the
// document dimensions the parent needs to place re-pinned annotations.
const proxyBeaconJS = `<script>(function(){
  function rel(){return location.pathname+location.search;}
  function metrics(){var e=document.documentElement;return {scrollX:window.scrollX,scrollY:window.scrollY,docW:e.scrollWidth,docH:e.scrollHeight};}
  function post(extra){try{parent.postMessage(Object.assign({__handcar:true,url:rel()},metrics(),extra),'*');}catch(e){}}
  function nav(){post({type:'nav'});}
  addEventListener('load',nav);addEventListener('popstate',nav);
  var _p=history.pushState;history.pushState=function(){var r=_p.apply(this,arguments);nav();return r;};
  var _r=history.replaceState;history.replaceState=function(){var r=_r.apply(this,arguments);nav();return r;};
  var tick=false;
  function onMove(){if(tick)return;tick=true;requestAnimationFrame(function(){tick=false;post({type:'scroll'});});}
  addEventListener('scroll',onMove,{passive:true});
  // A resize changes the document size the parent converts drawn boxes with.
  // It also fires when a hidden frame is shown: a combined session (#114) keeps
  // the frame mounted under display:none, where every size reads 0, and a box
  // drawn against 0x0 metrics is dropped.
  addEventListener('resize',onMove);
  // Locate-an-annotation: the parent posts {__handcarFocus,url,y} when the
  // user taps a sidebar entry. y is a 0..1 fraction of the document. If the
  // annotation lives on another page, navigate there (stashing the scroll for
  // after load); otherwise scroll it into view. Runs inside the iframe, so it
  // can do both — the parent can't (cross-origin reads/scroll are blocked).
  function scrollToFrac(f){var h=document.documentElement.scrollHeight;window.scrollTo({top:Math.max(0,f*h-80),behavior:'smooth'});}
  addEventListener('message',function(e){
    if(e.source!==parent)return;
    var d=e.data; if(!d||d.__handcarFocus!==true)return;
    var y=typeof d.y==='number'?d.y:0;
    // Another reviewer may have written the url: only a page of this site opens,
    // never a javascript: one or another host.
    var to=null; try{to=d.url?new URL(d.url,location.origin):null;}catch(_){return;}
    if(to && to.origin!==location.origin)return;
    if(d.url && d.url!==rel()){ try{sessionStorage.setItem('__handcarFocusY',String(y));}catch(_){} location.href=to.href; return; }
    scrollToFrac(y);
  });
  try{var py=sessionStorage.getItem('__handcarFocusY');if(py!==null){sessionStorage.removeItem('__handcarFocusY');setTimeout(function(){scrollToFrac(parseFloat(py));},60);}}catch(_){}
  // postMessage isn't queued for listeners that attach later, and the parent's
  // proxy-bridge attaches only after its deferred client connects — which can
  // be AFTER this (tiny) page has already loaded. Re-announce nav at a few
  // early delays so the bridge catches one once attached; it dedupes by url.
  [0,250,700,1500,3000].forEach(function(d){setTimeout(nav,d);});
})();</script>`

// ServerCookiePrefix starts the name of every cookie handcar sets. Cookies
// ignore ports, so the proxy receives the cookies of every handcar server on
// its host; none of them is forwarded to the proxied site.
const ServerCookiePrefix = "handcar-"

// dropServerCookies removes handcar's own cookies from an outgoing request,
// keeping the proxied site's.
func dropServerCookies(r *http.Request) {
	cookies := r.Cookies()
	kept := make([]string, 0, len(cookies))
	for _, c := range cookies {
		if !strings.HasPrefix(c.Name, ServerCookiePrefix) {
			kept = append(kept, c.String())
		}
	}
	if len(kept) == len(cookies) {
		return
	}
	r.Header.Del("Cookie")
	if len(kept) > 0 {
		r.Header.Set("Cookie", strings.Join(kept, "; "))
	}
}

// framePolicyKey holds, in a request's context, the policy that names who may
// frame the answer.
type framePolicyKey struct{}

func setFramePolicy(h http.Header, r *http.Request) {
	policy, _ := r.Context().Value(framePolicyKey{}).(string)
	h.Set("Content-Security-Policy", policy)
}

// NewExternalProxy builds the reverse proxy that fronts the user's live local
// server in `--external` mode. It runs on its OWN port (a separate origin from
// the handcar UI) so the app's root-relative URLs (`/api/…`, `/@vite/client`,
// its own websocket) resolve against the proxy root and forward cleanly with
// zero URL rewriting — the make-or-break property a same-origin path-prefix
// proxy can't provide. httputil.ReverseProxy upgrades websockets natively.
//
// For HTML navigations it strips framing/CSP blockers (so the page can be
// iframed by the UI) and injects proxyBeaconJS before </body>. In their place
// only the site itself and framers, the origins of the review's page for a
// request, may frame a response: the site takes the requests of its own page as
// its own, so a click in a page that someone else framed must not make one.
func NewExternalProxy(target *url.URL, framers func(*http.Request) []string) http.Handler {
	siteOrigin := originOf(target)
	rp := &httputil.ReverseProxy{}
	rp.Rewrite = func(pr *httputil.ProxyRequest) {
		pr.SetURL(target)
		pr.Out.Host = siteOrigin[strings.Index(siteOrigin, "//")+2:] // as in Origin: a site compares the two
		dropServerCookies(pr.Out)
		// The site sees its own address as the Host, so its own page must not
		// look like another site's.
		if fromProxiedPage(pr.In) {
			pr.Out.Header.Set("Origin", siteOrigin)
		}
		// Only document navigations get the beacon injected, so only those
		// need to come back uncompressed. Asset responses keep their
		// upstream compression untouched. A page also comes back whole, never as
		// a 304: the browser's stored copy can name the framers of an old review.
		if isHTMLNavigation(pr.Out) {
			pr.Out.Header.Del("Accept-Encoding")
			pr.Out.Header.Del("If-None-Match")
			pr.Out.Header.Del("If-Modified-Since")
		}
	}

	rp.ModifyResponse = func(resp *http.Response) error {
		// Allow the proxied page to be framed by the UI and allow the
		// injected inline beacon to run. A sandbox stays: the site puts one on
		// a page it does not trust to act as the site.
		resp.Header.Del("X-Frame-Options")
		policies := resp.Header.Values("Content-Security-Policy")
		// The headers of a 304 replace the stored ones. Without a policy of the
		// site it gets none here, or the stored sandbox would go.
		if resp.StatusCode != http.StatusNotModified || len(policies) > 0 {
			setFramePolicy(resp.Header, resp.Request)
			for _, s := range sandboxPolicies(policies) {
				resp.Header.Add("Content-Security-Policy", s)
			}
		}
		resp.Header.Del("Content-Security-Policy-Report-Only")
		if to := resp.Header.Get("Location"); to != "" {
			resp.Header.Set("Location", onThisOrigin(to, siteOrigin))
		}

		if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
			return nil
		}
		if resp.ContentLength > maxInjectableHTML {
			return nil
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxInjectableHTML+1))
		resp.Body.Close()
		if err != nil {
			return err
		}
		if len(body) > maxInjectableHTML {
			// Too large to safely buffer — pass the (already-read) bytes
			// straight back without injection.
			resp.Body = io.NopCloser(bytes.NewReader(body))
			return nil
		}
		out := injectBeacon(body)
		resp.Body = io.NopCloser(bytes.NewReader(out))
		resp.ContentLength = int64(len(out))
		resp.Header.Set("Content-Length", strconv.Itoa(len(out)))
		return nil
	}

	rp.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		slog.Debug("proxy upstream error", "url", r.URL.String(), "err", err)
		setFramePolicy(w.Header(), r)
		http.Error(w, "handcar: proxy target unreachable ("+target.String()+")", http.StatusBadGateway)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Not on w: rp clears its headers when the site sends some early (103).
		policy := strings.Join(append([]string{"frame-ancestors 'self'"}, framers(r)...), " ")
		rp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), framePolicyKey{}, policy)))
	})
}

// sandboxPolicies is the sandbox directive of each of the site's policies that
// has one. A header can hold several policies, with a comma between them.
func sandboxPolicies(headers []string) []string {
	var out []string
	for _, policy := range strings.Split(strings.Join(headers, ","), ",") {
		for _, d := range strings.Split(policy, ";") {
			if f := strings.Fields(d); len(f) > 0 && strings.EqualFold(f[0], "sandbox") {
				out = append(out, strings.Join(f, " "))
				break // a browser takes the first one of a policy
			}
		}
	}
	return out
}

// onThisOrigin is the address a redirect goes to, without its origin when that
// is the site's own: the browser then stays on the proxy.
func onThisOrigin(to, siteOrigin string) string {
	u, err := url.Parse(to)
	if err != nil || u.Host == "" || !strings.EqualFold(originOf(u), siteOrigin) || strings.HasPrefix(u.EscapedPath(), "//") {
		return to // "//x" on its own is another host
	}
	u.Scheme, u.Host, u.User = "", "", nil
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String()
}

// fromProxiedPage reports whether a page of the proxied site itself sent r: its
// Origin is the address r was sent to. The Origin of any other page goes to the
// site as it is, so that the site can still refuse it.
//
// The host alone proves nothing, since a page elsewhere can point its own name
// at this machine. The launch token's guard, in front of this handler, refuses
// that request: its cookie belongs to the host of the printed link.
func fromProxiedPage(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	return len(origins) == 1 && r.Host != "" && strings.EqualFold(origins[0], "http://"+r.Host)
}

// originOf is u's origin as a browser writes it: in lower case, and with no port
// when it is the scheme's own.
func originOf(u *url.URL) string {
	scheme, host := strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	switch {
	case scheme == "http":
		host = strings.TrimSuffix(host, ":80")
	case scheme == "https":
		host = strings.TrimSuffix(host, ":443")
	}
	return scheme + "://" + host
}

// isHTMLNavigation reports whether a request is a top-level document fetch
// (where the response is HTML we'll inject into), as opposed to an asset/XHR.
func isHTMLNavigation(req *http.Request) bool {
	return strings.Contains(req.Header.Get("Accept"), "text/html")
}

// injectBeacon places the beacon <script> just before the last </body>, or
// appends it if the document has no body close tag.
func injectBeacon(body []byte) []byte {
	inj := []byte(proxyBeaconJS)
	if i := bytes.LastIndex(body, []byte("</body>")); i >= 0 {
		out := make([]byte, 0, len(body)+len(inj))
		out = append(out, body[:i]...)
		out = append(out, inj...)
		out = append(out, body[i:]...)
		return out
	}
	return append(body, inj...)
}
