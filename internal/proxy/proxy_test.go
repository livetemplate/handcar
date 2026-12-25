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

// reviewPage is the page that may frame the site.
func reviewPage(*http.Request) []string { return []string{"http://127.0.0.1:4800"} }

func TestExternalProxyInjectsBeaconAndStripsFraming(t *testing.T) {
	upstream := newTestUpstream()
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	proxy := NewExternalProxy(target, reviewPage)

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
	if got := strings.Join(res.Header.Values("Content-Security-Policy"), " | "); got != "frame-ancestors 'self' http://127.0.0.1:4800" {
		t.Errorf("Content-Security-Policy = %q, want only the review's page and the site as framers", got)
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
	proxy := NewExternalProxy(target, reviewPage)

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
	proxy := NewExternalProxy(target, reviewPage)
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
	p := NewExternalProxy(target, reviewPage)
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
	p := NewExternalProxy(target, reviewPage)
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

// A page that the site sandboxed stays sandboxed: with the site's origin on its
// requests it could act as the site. The rest of the policy goes.
func TestSandboxPolicies(t *testing.T) {
	for _, c := range []struct {
		in   []string
		want string
	}{
		{nil, ""},
		{[]string{"default-src 'self'; frame-ancestors 'none'"}, ""},
		{[]string{"default-src 'self'; Sandbox  allow-scripts allow-forms"}, "Sandbox allow-scripts allow-forms"},
		{[]string{"sandbox"}, "sandbox"},
		{[]string{"img-src *, sandbox allow-scripts", "sandbox allow-forms; script-src x; sandbox"}, "sandbox allow-scripts | sandbox allow-forms"},
	} {
		if got := strings.Join(sandboxPolicies(c.in), " | "); got != c.want {
			t.Errorf("%q: %q, want %q", c.in, got, c.want)
		}
	}
}

// A redirect to the site's own address stays in the review; any other goes
// where it says.
func TestOnThisOrigin(t *testing.T) {
	const site = "http://localhost:5173"
	for in, want := range map[string]string{
		site + "/posts/1?a=b#c":       "/posts/1?a=b#c",
		"HTTP://LOCALHOST:5173/x":     "/x",
		site:                          "/",
		site + "/a%2Fb":               "/a%2Fb",
		"/posts/1":                    "/posts/1",
		"next":                        "next",
		"//cdn.example/x":             "//cdn.example/x",
		site + "//evil.example/":      site + "//evil.example/",
		"http://localhost:5174/x":     "http://localhost:5174/x",
		"https://localhost:5173/x":    "https://localhost:5173/x",
		"https://login.example/start": "https://login.example/start",
	} {
		if got := onThisOrigin(in, site); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

// The site gets a Host that its own Origin agrees with, however --external
// spells it.
func TestExternalProxyHostAgreesWithOrigin(t *testing.T) {
	for in, want := range map[string]string{"http://LocalHost:5173": "localhost:5173", "http://localhost:80": "localhost"} {
		target, _ := url.Parse(in)
		var host, origin string
		p := NewExternalProxy(target, reviewPage)
		old := http.DefaultTransport
		http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
			host, origin = r.Host, r.Header.Get("Origin")
			return &http.Response{StatusCode: 204, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
		})
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		req.Header.Set("Origin", "http://"+req.Host)
		p.ServeHTTP(httptest.NewRecorder(), req)
		http.DefaultTransport = old
		if host != want || origin != "http://"+want {
			t.Errorf("%s: Host %q, Origin %q, want both %s", in, host, origin, want)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A site can send headers early (103) before its answer. The rule about who may
// frame the page must be on the answer, also when none follows.
func TestExternalProxyFramersAfterEarlyHints(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", "</app.css>; rel=preload; as=style")
		w.WriteHeader(http.StatusEarlyHints)
		if r.URL.Path == "/dies" {
			panic(http.ErrAbortHandler)
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<body>hi</body>")
	}))
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	front := httptest.NewServer(NewExternalProxy(target, reviewPage))
	defer front.Close()
	for path, status := range map[string]int{"/": http.StatusOK, "/dies": http.StatusBadGateway} {
		res, err := http.Get(front.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != status {
			t.Errorf("%s: status %d, want %d", path, res.StatusCode, status)
		}
		if got := strings.Join(res.Header.Values("Content-Security-Policy"), " | "); got != "frame-ancestors 'self' http://127.0.0.1:4800" {
			t.Errorf("%s: Content-Security-Policy = %q, want the framers", path, got)
		}
	}
}

// The headers of a 304 replace those the browser stored with the page. A site
// that leaves its policy out of a 304 must not lose the page's sandbox by it.
func TestExternalProxyRevalidationKeepsSandbox(t *testing.T) {
	const framersPolicy = "frame-ancestors 'self' http://127.0.0.1:4800"
	var policyOn304 string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		if r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "" {
			if policyOn304 != "" {
				w.Header().Set("Content-Security-Policy", policyOn304)
			}
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Security-Policy", "sandbox allow-scripts")
		_, _ = io.WriteString(w, "<body>hi</body>")
	}))
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	p := NewExternalProxy(target, reviewPage)
	for _, tc := range []struct {
		name, accept, policyOn304 string
		status                    int
		want                      string
	}{
		{"opening the page asks for all of it", "text/html", "", http.StatusOK, framersPolicy + " | sandbox allow-scripts"},
		{"a script's request leaves the stored policy alone", "*/*", "", http.StatusNotModified, ""},
		{"a policy on the 304 counts", "*/*", "sandbox", http.StatusNotModified, framersPolicy + " | sandbox"},
	} {
		policyOn304 = tc.policyOn304
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Accept", tc.accept)
		req.Header.Set("If-None-Match", `"v1"`)
		req.Header.Set("If-Modified-Since", "Fri, 25 Dec 2026 00:00:00 GMT")
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Errorf("%s: status %d, want %d", tc.name, rec.Code, tc.status)
		}
		if got := strings.Join(rec.Result().Header.Values("Content-Security-Policy"), " | "); got != tc.want {
			t.Errorf("%s: Content-Security-Policy = %q, want %q", tc.name, got, tc.want)
		}
	}
}
