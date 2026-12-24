package main

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCheckProxyPortFlag(t *testing.T) {
	for _, c := range []struct {
		proxy, port int
		noExternal  bool
		want        string
	}{
		{0, 0, false, ""},
		{0, 8080, true, ""},
		{4801, 4800, false, ""},
		{4800, 4800, false, "the port of the review page"},
		{-1, 0, false, "1 to 65535"},
		{70000, 0, false, "1 to 65535"},
		{4801, 0, true, "--no-external"},
	} {
		err := checkProxyPortFlag(c.proxy, c.port, c.noExternal)
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

// freePort is a port that nothing listens on now.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// launchSite runs handcar on a live site and returns its PROXY line's URL and
// its link.
func launchSite(t *testing.T, args ...string) (proxy, ready string) {
	t.Helper()
	cmd := exec.Command(prereviewBin(t), append([]string{"--no-update", "--host", "127.0.0.1"}, args...)...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	startChild(t, cmd)
	lines := make(chan string)
	go func() {
		defer close(lines)
		for sc := bufio.NewScanner(out); sc.Scan(); {
			lines <- sc.Text()
		}
	}()
	timeout := time.After(20 * time.Second)
	for proxy == "" || ready == "" {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatal("handcar ended before it printed READY and PROXY")
			}
			if v, ok := strings.CutPrefix(l, "PROXY "); ok {
				proxy = v
			}
			if v, ok := strings.CutPrefix(l, "READY "); ok {
				ready = v
			}
		case <-timeout:
			t.Fatal("handcar printed no READY and PROXY in time")
		}
	}
	go func() { // the pipe must not fill
		for range lines {
		}
	}()
	return proxy, ready
}

// The live site keeps its origin over a relaunch: --replace frees the port
// before the new proxy opens it, with a request of a browser still open.
func TestLaunch_ProxyPortStaysOverReplace(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "the site")
		if r.URL.Path == "/slow" {
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
	}))
	defer site.Close()
	port, dir := freePort(t), t.TempDir()
	args := []string{"--external", site.URL, "--out", dir, "--proxy-port", strconv.Itoa(port)}
	want := "http://127.0.0.1:" + strconv.Itoa(port) + "/"

	// open is a browser that followed the review's link: the token becomes a cookie.
	open := func(proxy, ready string) func(path string) *http.Response {
		jar, _ := cookiejar.New(nil)
		client := &http.Client{Jar: jar}
		get := func(url string) *http.Response {
			t.Helper()
			resp, err := client.Get(url)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { resp.Body.Close() })
			return resp
		}
		get(ready)
		return func(path string) *http.Response { t.Helper(); return get(proxy + path) }
	}
	proxy, ready := launchSite(t, args...)
	if proxy != want {
		t.Fatalf("PROXY %s, want %s", proxy, want)
	}
	slow := open(proxy, ready)("slow") // stays open
	b := make([]byte, len("the site"))
	if _, err := io.ReadFull(slow.Body, b); err != nil || string(b) != "the site" {
		t.Fatalf("the first proxy serves %q, %v", b, err)
	}

	proxy, ready = launchSite(t, append(args, "--replace")...)
	if proxy != want {
		t.Fatalf("after --replace: PROXY %s, want %s", proxy, want)
	}
	body, _ := io.ReadAll(open(proxy, ready)("").Body)
	if string(body) != "the site" {
		t.Errorf("the new proxy serves %q", body)
	}
}

// A taken port stops the launch and names the flag, also when no live site is up
// yet: the review never opens with another port than the one asked for.
func TestLaunch_ProxyPortTaken(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	for name, args := range map[string][]string{
		"live site": {"--external", "http://127.0.0.1:1", "--out", t.TempDir()},
		"files":     {t.TempDir()},
	} {
		cmd := exec.Command(prereviewBin(t), append([]string{"--no-update", "--host", "127.0.0.1", "--proxy-port", port}, args...)...)
		timer := time.AfterFunc(20*time.Second, func() { _ = cmd.Process.Kill() })
		out, err := cmd.CombinedOutput()
		timer.Stop()
		if err == nil || strings.Contains(string(out), "READY") || !strings.Contains(string(out), "--proxy-port "+port) {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
}

// Only this review's page may frame the live site, at each port it has.
func TestSharingFramers(t *testing.T) {
	s := &sharing{page: outlet{port: 4800, on: map[string]int{"10.0.0.2": 4800, "10.0.0.3": 4900}}}
	for host, want := range map[string]string{
		"127.0.0.1:4801": "http://127.0.0.1:4800 http://127.0.0.1:4900",
		"box":            "http://box:4800 http://box:4900",
		"[::1]:4801":     "http://*:4800 http://*:4900",
	} {
		if got := strings.Join(s.framers(&http.Request{Host: host}), " "); got != want {
			t.Errorf("%s: %s, want %s", host, got, want)
		}
	}
	s = &sharing{publicURL: "https://vm.example:4799/", page: outlet{port: 4799}}
	if got := s.framers(&http.Request{Host: "vm.example:4801"}); len(got) != 2 || got[1] != "https://vm.example:4799" {
		t.Errorf("with a public URL: %v", got)
	}
}
