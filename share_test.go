package main

import (
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/netaddr"
	"github.com/livetemplate/handcar/internal/review"
)

// privateAddrs makes this machine hold the given addresses, for the test.
func privateAddrs(t *testing.T, addrs ...netaddr.Addr) {
	t.Helper()
	t.Cleanup(netaddr.Stub(netaddr.Sources{Env: func(string) string { return "" }, Addrs: func() []netaddr.Addr { return addrs }}))
}

// shareServer is a review server on this machine whose page says who asks.
func shareServer(t *testing.T) launchToken {
	t.Helper()
	token := newLaunchToken()
	token.guests = &sharing{bindHost: "127.0.0.1"}
	page := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "for "+review.GuestOf(r.Context()))
	})
	srv := httptest.NewServer(guardedHandler(token, page, nil))
	t.Cleanup(srv.Close)
	token.guests.serves(srv.Config, srv.Listener.Addr().(*net.TCPAddr).Port)
	return token
}

func TestShare_LinkNamesItsGuest(t *testing.T) {
	token := shareServer(t)
	sara, li := token.guests.guest("Sara"), token.guests.guest("Li")
	if again := token.guests.guest("SARA"); again.pass.value != sara.pass.value {
		t.Error("the same name got a second link")
	}
	base := "http://127.0.0.1:" + strconv.Itoa(token.guests.page.port)
	get := func(url string) (int, string) {
		jar, _ := cookiejar.New(nil)
		resp, err := (&http.Client{Jar: jar}).Get(url)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	for want, pass := range map[string]launchToken{"for ": token, "for Sara": sara.pass, "for Li": li.pass} {
		if code, body := get(pass.url(base)); code != http.StatusOK || body != want {
			t.Errorf("link for %q answers %d %q", want, code, body)
		}
	}
	if code, _ := get(base + "/"); code != http.StatusForbidden {
		t.Errorf("no link at all answers %d", code)
	}
}

// A review on this machine only listens on another address from the first link
// on, at the same port, and still asks for a link there.
func TestShare_OpensAnAddress(t *testing.T) {
	const other = "127.0.0.3" // stands in for a private address
	s := shareServer(t).guests
	if err := s.page.listen(other, true); err != nil {
		t.Skip("this system has one loopback address only")
	}
	if s.page.on[other] != s.page.port {
		t.Errorf("port %d there, want the same as here, %d", s.page.on[other], s.page.port)
	}
	resp, err := http.Get("http://" + other + ":" + strconv.Itoa(s.page.port) + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("without a link: %d", resp.StatusCode)
	}
}

func TestShare_Addresses(t *testing.T) {
	lan := netaddr.Addr{IP: net.ParseIP("192.168.1.5"), Iface: "eth0"}
	vpn := netaddr.Addr{IP: net.ParseIP("100.64.1.5"), Iface: "tun0", Tunnel: true}
	for name, tc := range map[string]struct {
		bind, public string
		addrs        []netaddr.Addr
		want         string
	}{
		"bound to the VPN": {"100.64.1.5", "", []netaddr.Addr{lan, vpn}, "http://100.64.1.5:80 " + netVPN},
		"bound everywhere": {"0.0.0.0", "", []netaddr.Addr{lan, vpn}, "http://192.168.1.5:80 " + netLocal + "|http://100.64.1.5:80 " + netVPN},
		"behind a proxy":   {"127.0.0.1", "https://x.example", nil, "https://x.example At this review's address"},
		"no other network": {"127.0.0.1", "", nil, "error"},
	} {
		t.Run(name, func(t *testing.T) {
			privateAddrs(t, tc.addrs...)
			s := &sharing{bindHost: tc.bind, publicURL: tc.public}
			s.page.port = 80
			bases, err := s.bases()
			var got []string
			for _, b := range bases {
				got = append(got, b.URL+" "+b.Network)
			}
			if err != nil {
				got = []string{"error"}
			}
			if s := strings.Join(got, "|"); s != tc.want {
				t.Errorf("got %q, want %q (%v)", s, tc.want, err)
			}
		})
	}
}

// A guest's browser gets none of the Library's routes, key or not.
func TestShare_LibraryRoutesRefuseGuests(t *testing.T) {
	h := guardLibraryRoute(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/_library-export", nil)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	h(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("the owner: %d", w.Code)
	}
	w = httptest.NewRecorder()
	h(w, r.WithContext(review.WithGuest(r.Context(), "Sara")))
	if w.Code != http.StatusForbidden {
		t.Errorf("a guest: %d, want 403", w.Code)
	}
}
