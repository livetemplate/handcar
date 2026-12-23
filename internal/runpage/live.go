package runpage

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/livetemplate/livetemplate"
)

// The timeline at /_run/ is a livetemplate page: one goroutine looks at the
// run about once a second, and pushes a new render to every device that has
// the page open when what the page shows changed. Nothing reloads it.

// oneGroup puts every connection in one session group, so a push reaches each
// device that has the page open. The run's token is checked before a request
// gets here; this is not the gate.
type oneGroup struct{}

func (oneGroup) Identify(*http.Request) (string, error)                { return "", nil }
func (oneGroup) GetSessionGroup(*http.Request, string) (string, error) { return "run", nil }

// followParam marks the timeline the run's address redirects to. Only it
// opens a review that was already waiting when its socket connects: a
// timeline the reviewer opened from a review stays where they put it.
const followParam = "follow"

// paceParam marks the timeline a choice on the Ask me card leads to: the card
// is still open there. The card is the browser's own <details>, so later pushes
// leave it as the reviewer has it (lvt-ignore-attrs).
const paceParam = "ask"

// lookEvery is how often the run's state is read for a change.
const lookEvery = time.Second

// live is the timeline's livetemplate side, made once per Server.
type live struct {
	handler http.Handler
	ctl     *controller
}

// controller holds the session the pushes go through.
type controller struct {
	s       *Server
	mu      sync.Mutex
	session livetemplate.Session
	watch   sync.Once
}

// Mount draws the timeline as the run is now. A page reached by the run's
// address follows the run into its next review (followParam).
func (c *controller) Mount(_ view, ctx *livetemplate.Context) (view, error) {
	v, err := c.s.timeline()
	v.Follow = ctx.GetString(followParam) != ""
	v.PaceOpen = ctx.GetString(paceParam) != ""
	return v, err
}

// OnConnect keeps the session for the pushes, and starts the one goroutine
// that looks for changes. livetemplate has just run Mount for this connection.
// A page that follows the run, and connects again after a phone slept
// through a push, opens the review that waits now.
func (c *controller) OnConnect(v view, ctx *livetemplate.Context) (view, error) {
	c.mu.Lock()
	c.session = ctx.Session()
	c.mu.Unlock()
	c.watch.Do(func() { go c.look() })
	if v.Follow && v.Waiting {
		v.Opening = v.Open
	}
	return v, nil
}

// Refresh is what a push runs on each open page: the timeline again. The
// page opens the review the first time one is waiting.
func (c *controller) Refresh(v view, _ *livetemplate.Context) (view, error) {
	return c.next(v)
}

// next is the timeline after v. A review that is waiting now, and was not in
// v, gets a one-time refresh into it: Chromium follows a meta refresh put into
// the page, and the Open button stays for a browser that does not.
func (c *controller) next(v view) (view, error) {
	n, err := c.s.timeline()
	if err != nil {
		return v, err
	}
	n.Follow = v.Follow
	if n.Waiting && (!v.Waiting || v.Opening == n.Open) {
		n.Opening = n.Open
	}
	return n, nil
}

// look pushes a new render when what the timeline shows changed.
func (c *controller) look() {
	var last [32]byte
	for range time.Tick(lookEvery) {
		v, err := c.s.timeline()
		if err != nil {
			continue
		}
		data, _ := json.Marshal(v)
		sum := sha256.Sum256(data)
		if sum == last {
			continue
		}
		c.mu.Lock()
		session := c.session
		c.mu.Unlock()
		if err := session.TriggerAction("Refresh", nil); err != nil && !errors.Is(err, livetemplate.ErrSessionDisconnected) {
			slog.Warn("run page: push failed", "err", err)
			continue
		}
		last = sum
	}
}

// timeline is the view of the page at /_run/.
func (s *Server) timeline() (view, error) {
	run, err := s.Store.Load(s.ID)
	if err != nil {
		return view{}, err
	}
	now, live := s.current(run)
	v := s.view(run, "", now, live, "")
	v.Live = true
	return v, nil
}

// liveHandler is the timeline's handler, made on first use. The templates
// are written to a folder for livetemplate to parse, and removed once parsed.
func (s *Server) liveHandler() (http.Handler, error) {
	s.once.Do(func() {
		dir, err := os.MkdirTemp("", "handcar-run-*")
		if err != nil {
			s.liveErr = err
			return
		}
		defer os.RemoveAll(dir)
		files := []string{filepath.Join(dir, "page.tmpl"), filepath.Join(dir, "icons.tmpl")}
		for i, text := range []string{pageHTML, iconText()} {
			if err := os.WriteFile(files[i], []byte(text), 0o600); err != nil {
				s.liveErr = err
				return
			}
		}
		tmpl, err := livetemplate.New("run", livetemplate.WithParseFiles(files...), livetemplate.WithAuthenticator(oneGroup{}), livetemplate.WithWebSocketCompression())
		if err != nil {
			s.liveErr = fmt.Errorf("the run page's template: %w", err)
			return
		}
		ctl := &controller{s: s}
		initial := view{}
		s.live = &live{handler: tmpl.Handle(ctl, livetemplate.AsState(&initial)), ctl: ctl}
	})
	if s.liveErr != nil {
		return nil, s.liveErr
	}
	return s.live.handler, nil
}

// noGroupCookie drops the livetemplate-id cookie livetemplate sets on a page.
// The run page and the review it forwards share an origin, and the review
// keys its own sessions by that cookie: a constant one from this page would
// put every device in one session of the review.
type noGroupCookie struct{ http.ResponseWriter }

func (w *noGroupCookie) strip() {
	h := w.Header()
	kept := h.Values("Set-Cookie")[:0:0]
	for _, c := range h.Values("Set-Cookie") {
		if !strings.HasPrefix(c, "livetemplate-id=") {
			kept = append(kept, c)
		}
	}
	h.Del("Set-Cookie")
	for _, c := range kept {
		h.Add("Set-Cookie", c)
	}
}

func (w *noGroupCookie) WriteHeader(code int) { w.strip(); w.ResponseWriter.WriteHeader(code) }

func (w *noGroupCookie) Write(b []byte) (int, error) {
	w.strip()
	return w.ResponseWriter.Write(b)
}

func (w *noGroupCookie) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *noGroupCookie) Unwrap() http.ResponseWriter { return w.ResponseWriter }
