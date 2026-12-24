//go:build browser

package e2e

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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
