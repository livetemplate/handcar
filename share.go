package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/livetemplate/handcar/internal/netaddr"
	"github.com/livetemplate/handcar/internal/openlink"
	"github.com/livetemplate/handcar/internal/review"
)

// sharing is who the review is shared with (review/share.go), and the
// addresses their links use.
//
// Each guest has a token of their own, and the name goes with it, so a request
// is a guest's or the owner's by which cookie it carries. A review that listens
// on this machine only starts to listen on its private-network addresses too,
// at the first link: without that no link could work. Nothing else widens where
// a review listens.
type sharing struct {
	bindHost, publicURL string
	// needsSite: the review is of the live site alone, so an address that
	// cannot show the site gets no link.
	needsSite bool

	mu     sync.Mutex
	guests []guest
	page   outlet // the review's server
	site   outlet // the live site's proxy, when there is one
}

// guest is one person with a link.
type guest struct {
	name string
	pass launchToken
}

// outlet is a server and the extra addresses it was made to listen on.
type outlet struct {
	srv  *http.Server
	port int
	on   map[string]int // address → its port there
}

// listen makes the server answer at ip too, on the port it has elsewhere if
// that is free there. anyPort lets it take another.
func (l *outlet) listen(ip string, anyPort bool) error {
	if l.srv == nil || l.on[ip] != 0 {
		return nil
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(ip, fmt.Sprint(l.port)))
	if err != nil && anyPort {
		ln, err = net.Listen("tcp", net.JoinHostPort(ip, "0"))
	}
	if err != nil {
		return err
	}
	if l.on == nil {
		l.on = map[string]int{}
	}
	l.on[ip] = ln.Addr().(*net.TCPAddr).Port
	srv := l.srv
	go func() { // srv.Shutdown closes ln with the server's own listener
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("shared address", "addr", ip, "err", err)
		}
	}()
	return nil
}

// serves gives s the review's server. Call it before the first request.
func (s *sharing) serves(srv *http.Server, port int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.page.srv, s.page.port = srv, port
}

// addSite gives s the live site's proxy, which may start after a link was
// made. The page asks for it on the same port at whatever address it was opened
// by, so no other port will do.
func (s *sharing) addSite(srv *http.Server, port int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.site.srv, s.site.port = srv, port
	for ip := range s.page.on {
		_ = s.listenSite(ip)
	}
}

// framers are the origins that may frame the live site for r: this review's
// page, at the host the browser reached the site by (review.proxyURLFor).
func (s *sharing) framers(r *http.Request) []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if strings.Contains(host, ":") {
		host = "*" // a policy cannot name an IPv6 address; the port still counts
	}
	ports := []int{s.page.port}
	for _, p := range s.page.on { // a shared address can have a port of its own
		ports = append(ports, p)
	}
	slices.Sort(ports)
	var out []string
	for _, p := range slices.Compact(ports) {
		out = append(out, fmt.Sprintf("http://%s:%d", host, p))
	}
	if u, err := url.Parse(s.publicURL); err == nil && u.Host != "" {
		out = append(out, u.Scheme+"://"+u.Host)
	}
	return out
}

func (s *sharing) listenSite(ip string) error {
	err := s.site.listen(ip, false)
	if err != nil {
		slog.Warn("the live site is not shared at this address", "addr", ip, "err", err)
	}
	return err
}

// share returns name's link, made now unless they already have one. It is the
// controller's ShareWith.
func (s *sharing) share(name string) (review.Share, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	bases, err := s.bases()
	if err != nil {
		return review.Share{}, err
	}
	g := s.guest(name)
	out := review.Share{Name: g.name}
	for _, b := range bases {
		out.Links = append(out.Links, review.ShareLink{URL: g.pass.url(b.URL), Network: b.Network})
	}
	return out, nil
}

// guest is name's record, added when it is new. Case does not tell two people
// apart. s.mu is held.
func (s *sharing) guest(name string) guest {
	for _, g := range s.guests {
		if strings.EqualFold(g.name, name) {
			return g
		}
	}
	g := guest{name: name, pass: newLaunchToken()}
	s.guests = append(s.guests, g)
	return g
}

const (
	netVPN   = "On your VPN"
	netLocal = "On your local network"
)

// bases is where another device reaches this review, with no token yet. s.mu
// is held.
func (s *sharing) bases() ([]review.ShareLink, error) {
	if s.publicURL != "" {
		return []review.ShareLink{{URL: s.publicURL, Network: "At this review's address"}}, nil
	}
	addrs := netaddr.PrivateAddrs()
	at := func(ip string, port int, network string) review.ShareLink {
		return review.ShareLink{URL: "http://" + net.JoinHostPort(ip, fmt.Sprint(port)), Network: network}
	}
	network := func(a netaddr.Addr) string {
		if a.Tunnel {
			return netVPN
		}
		return netLocal
	}
	bound := net.ParseIP(s.bindHost)
	loopback := s.bindHost == "localhost" || (bound != nil && bound.IsLoopback())
	everywhere := s.bindHost == "" || (bound != nil && bound.IsUnspecified())
	if !loopback && !everywhere {
		label := "At this review's address"
		for _, a := range addrs {
			if a.IP.Equal(bound) {
				label = network(a)
			}
		}
		return []review.ShareLink{at(s.bindHost, s.page.port, label)}, nil
	}
	var out []review.ShareLink
	var failed error
	for _, a := range addrs {
		ip, port := a.IP.String(), s.page.port
		if loopback {
			if err := s.page.listen(ip, true); err != nil {
				failed = err
				continue
			}
			if err := s.listenSite(ip); err != nil && s.needsSite {
				failed = err
				continue
			}
			port = s.page.on[ip]
		}
		out = append(out, at(ip, port, network(a)))
	}
	switch {
	case len(out) > 0:
		return out, nil
	case failed != nil:
		return nil, fmt.Errorf("handcar could not open an address for the link: %w", failed)
	}
	return nil, errors.New("This machine is on no private network, so no other device can open a link. Connect to one and try again.")
}

// admit is openlink.Admit for the guests: it reports whose request r is.
func (s *sharing) admit(w http.ResponseWriter, r *http.Request) (name string, answered bool) {
	if s == nil {
		return "", false
	}
	s.mu.Lock()
	guests := s.guests
	s.mu.Unlock()
	for _, g := range guests {
		if admitted, answered := openlink.Admit(w, r, g.pass.cookie, g.pass.value); answered || admitted {
			return g.name, answered
		}
	}
	return "", false
}
