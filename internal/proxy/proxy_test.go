package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// newTestUpstream is a stand-in "live local site": an HTML root that advertises
// framing/CSP blockers, plus a non-HTML asset at a root-relative path.
func newTestUpstream() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
			_, _ = io.WriteString(w, "<html><head></head><body>hi</body></html>")
		case "/app.js":
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = io.WriteString(w, "console.log(1)")
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestExternalProxyInjectsBeaconAndStripsFraming(t *testing.T) {
	upstream := newTestUpstream()
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	proxy := NewExternalProxy(target)

	// HTML navigation: beacon injected, framing/CSP stripped, original kept.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)
	res := rec.Result()
	body, _ := io.ReadAll(res.Body)
	bs := string(body)

	if got := res.Header.Get("X-Frame-Options"); got != "" {
		t.Errorf("X-Frame-Options not stripped: %q", got)
	}
	if got := res.Header.Get("Content-Security-Policy"); got != "" {
		t.Errorf("Content-Security-Policy not stripped: %q", got)
	}
	if !strings.Contains(bs, "__handcar") {
		t.Errorf("beacon not injected: %q", bs)
	}
	if !strings.Contains(bs, "<body>hi") {
		t.Errorf("original document body lost: %q", bs)
	}
	beaconAt := strings.Index(bs, "__handcar")
	bodyCloseAt := strings.Index(bs, "</body>")
	if beaconAt < 0 || bodyCloseAt < 0 || beaconAt > bodyCloseAt {
		t.Errorf("beacon must be injected before </body>: beacon@%d body@%d", beaconAt, bodyCloseAt)
	}
}

func TestExternalProxyPassesAssetsThrough(t *testing.T) {
	upstream := newTestUpstream()
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	proxy := NewExternalProxy(target)

	// A root-relative asset must forward verbatim — no beacon, byte-identical.
	req := httptest.NewRequest(http.MethodGet, "/app.js", nil)
	req.Header.Set("Accept", "*/*")
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)
	body, _ := io.ReadAll(rec.Result().Body)
	if got := string(body); got != "console.log(1)" {
		t.Errorf("asset altered in transit: %q", got)
	}
	if strings.Contains(string(body), "__handcar") {
		t.Errorf("beacon must not be injected into non-HTML assets")
	}
}

func TestExternalProxyUnreachableTarget(t *testing.T) {
	// Nothing is listening here; the proxy should answer 502, not panic/hang.
	target, _ := url.Parse("http://127.0.0.1:1") // port 1: reliably refused
	proxy := NewExternalProxy(target)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)
	if rec.Result().StatusCode != http.StatusBadGateway {
		t.Errorf("unreachable target: want 502, got %d", rec.Result().StatusCode)
	}
}

// The proxied site gets its own cookies and none of handcar's, whichever
// handcar server on the host set them.
func TestExternalProxyDropsServerCookies(t *testing.T) {
	var got string
	upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Cookie")
	}))
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	p := NewExternalProxy(target)
	for _, tc := range []struct{ name, in, want string }{
		{"mixed", "session=app; " + ServerCookiePrefix + "aaa=t1; " + ServerCookiePrefix + "bbb=t2; theme=dark", "session=app; theme=dark"},
		{"only handcar", ServerCookiePrefix + "aaa=t1", ""},
		{"only the site", "session=app", "session=app"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/app.js", nil)
		req.Header.Set("Cookie", tc.in)
		p.ServeHTTP(httptest.NewRecorder(), req)
		if got != tc.want {
			t.Errorf("%s: site got Cookie %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A request of the proxied page itself carries the site's own origin, so a site
// that checks it needs no list. Every other origin arrives unchanged, or the
// site could no longer refuse another page.
func TestExternalProxyOrigin(t *testing.T) {
	var got []string
	upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = r.Header.Values("Origin")
	}))
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	p := NewExternalProxy(target)
	const host = "127.0.0.1:4801"
	for _, tc := range []struct{ name, in, want string }{
		{"the proxied page", "http://" + host, upstream.URL},
		{"another port on this machine, as the review page", "http://127.0.0.1:4800", "http://127.0.0.1:4800"},
		{"another site", "https://evil.example", "https://evil.example"},
		{"a host that starts the same", "http://" + host + ".evil.example", "http://" + host + ".evil.example"},
		{"another scheme", "https://" + host, "https://" + host},
		{"a sandboxed page", "null", "null"},
		{"no origin", "", ""},
	} {
		for _, upgrade := range []bool{false, true} {
			req := httptest.NewRequest(http.MethodPost, "/save", nil)
			req.Host = host
			if tc.in != "" {
				req.Header.Set("Origin", tc.in)
			}
			if upgrade { // a WebSocket's handshake
				req.Method = http.MethodGet
				req.Header.Set("Connection", "Upgrade")
				req.Header.Set("Upgrade", "websocket")
			}
			p.ServeHTTP(httptest.NewRecorder(), req)
			if s := strings.Join(got, ","); s != tc.want {
				t.Errorf("%s (upgrade %v): the site got Origin %q, want %q", tc.name, upgrade, s, tc.want)
			}
		}
	}
}

func TestOriginOf(t *testing.T) {
	for in, want := range map[string]string{
		"http://localhost:5173/app": "http://localhost:5173",
		"HTTP://LocalHost:80":       "http://localhost",
		"https://app.test:443/":     "https://app.test",
		"https://app.test:80":       "https://app.test:80",
		"http://[::1]:8080":         "http://[::1]:8080",
	} {
		u, err := url.Parse(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := originOf(u); got != want {
			t.Errorf("originOf(%s) = %s, want %s", in, got, want)
		}
	}
}
