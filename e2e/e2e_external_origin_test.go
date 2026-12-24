//go:build browser

package e2e

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/gorilla/websocket"
)

// TestE2E_ExternalSiteChecksOrigin: a site that accepts a form and a WebSocket
// from its own pages only works in the review with nothing to set up. The page
// posts a real form, and the page it gets opens the socket.
func TestE2E_ExternalSiteChecksOrigin(t *testing.T) {
	saved, socket := make(chan string, 1), make(chan string, 1)
	report := func(c chan string, s string) {
		select {
		case c <- s:
		default: // a reload only repeats it
		}
	}
	html := func(w http.ResponseWriter, body string) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<!doctype html><html><body>"+body+"</body></html>")
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			html(w, `<form method="post" action="/save"><input name="name" value="x"></form><script>document.forms[0].submit()</script>`)
		case "/save":
			if o := r.Header.Get("Origin"); r.Method != http.MethodPost || o != "http://"+r.Host {
				report(saved, fmt.Sprintf("refused: %s with Origin %q on host %q", r.Method, o, r.Host))
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			report(saved, "ok")
			html(w, `<h1>Saved</h1><script>new WebSocket("ws://"+location.host+"/ws")</script>`)
		case "/ws":
			var up websocket.Upgrader // its own check wants the Origin to be the Host
			c, err := up.Upgrade(w, r, nil)
			if err != nil {
				report(socket, fmt.Sprintf("refused: %v, Origin %q on host %q", err, r.Header.Get("Origin"), r.Host))
				return
			}
			report(socket, "ok")
			c.Close()
		default:
			http.NotFound(w, r)
		}
	}))
	defer site.Close()

	p := bootChromeExternal(t, site.URL, 1200, 900)
	diag := captureDiag(t, p)
	if err := chromedp.Run(p.ctx, chromedp.Navigate(p.url), chromedp.WaitVisible(`iframe`, chromedp.ByQuery)); err != nil {
		t.Fatalf("open the review: %v%s", err, diag())
	}
	for _, c := range []struct {
		what string
		got  chan string
	}{{"form post", saved}, {"WebSocket", socket}} {
		select {
		case s := <-c.got:
			if s != "ok" {
				t.Fatalf("%s: %s%s", c.what, s, diag())
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("the %s never reached the site%s", c.what, diag())
		}
	}
}

// TestE2E_ExternalSiteStaysProtected: what the site did not let a page do, the
// review does not let it do either. A page the site sandboxed does not act as
// the site, and a page of someone else, on another port of this machine, cannot
// show the site in a frame to steal a click.
func TestE2E_ExternalSiteStaysProtected(t *testing.T) {
	sandboxed, ran, tried := make(chan string, 1), make(chan string, 8), make(chan string, 1)
	// Someone else's server: it hears that the sandboxed script ran to its end,
	// and shows the address in its query in a frame.
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/tried" {
			select {
			case tried <- "":
			default:
			}
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprintf(w, `<!doctype html><body><iframe src=%q onload="document.body.id='tried'"></iframe>`, r.URL.Query().Get("frame"))
	}))
	defer other.Close()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/":
			_, _ = io.WriteString(w, `<!doctype html><h1>Site</h1><iframe src="/upload"></iframe><script>fetch("/ran", {method: "POST"})</script>`)
		case "/upload":
			w.Header().Set("Content-Security-Policy", "default-src *; sandbox allow-scripts")
			_, _ = fmt.Fprintf(w, `<!doctype html><script>fetch("/delete", {method: "POST", mode: "no-cors"}).finally(() => fetch(%q, {mode: "no-cors"}))</script>`, other.URL+"/tried")
		case "/delete":
			select {
			case sandboxed <- r.Header.Get("Origin"):
			default:
			}
		case "/ran":
			ran <- r.Header.Get("Origin")
		default:
			http.NotFound(w, r)
		}
	}))
	defer site.Close()

	p := bootChromeExternal(t, site.URL, 1200, 900)
	diag := captureDiag(t, p)
	var proxied string
	if err := chromedp.Run(p.ctx, chromedp.Navigate(p.url), chromedp.WaitVisible(`iframe`, chromedp.ByQuery),
		chromedp.Evaluate(`document.querySelector('iframe').src`, &proxied)); err != nil {
		t.Fatalf("open the review: %v%s", err, diag())
	}
	wait := func(what string, c chan string) string {
		t.Helper()
		select {
		case s := <-c:
			return s
		case <-time.After(20 * time.Second):
			t.Fatalf("%s: nothing came%s", what, diag())
			return ""
		}
	}
	if o := wait("the page's own request", ran); o != site.URL {
		t.Errorf("the page's own request had Origin %q, want %q", o, site.URL)
	}
	// Its request carries no cookie of the review's, so it does not get through.
	wait("the end of the sandboxed page's script", tried)
	if len(sandboxed) != 0 {
		t.Errorf("the sandboxed page posted to the site as %q%s", <-sandboxed, diag())
	}

	// The same browser, which holds the review's cookie.
	for len(ran) > 0 {
		<-ran
	}
	if err := chromedp.Run(p.ctx, chromedp.Navigate(other.URL+"/?frame="+url.QueryEscape(proxied)), chromedp.WaitReady(`#tried`, chromedp.ByQuery), chromedp.Sleep(time.Second)); err != nil {
		t.Fatalf("open the other page: %v%s", err, diag())
	}
	if len(ran) != 0 {
		t.Errorf("a page on another port framed the live site, and it ran%s", diag())
	}
}
