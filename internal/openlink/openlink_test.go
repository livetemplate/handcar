package openlink

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const cookieName, secret = "handcar-test", "s3cret"

func ask(method, target string, withCookie bool) (rec *httptest.ResponseRecorder, admitted, answered bool) {
	r := httptest.NewRequest(method, "http://127.0.0.1"+target, nil)
	if withCookie {
		r.AddCookie(&http.Cookie{Name: cookieName, Value: secret})
	}
	rec = httptest.NewRecorder()
	admitted, answered = Admit(rec, r, cookieName, secret)
	return rec, admitted, answered
}

func TestAdmit_Link(t *testing.T) {
	rec, admitted, answered := ask("GET", "/a/b.html?x=1&token="+secret, false)
	next := rec.Header().Get("Location")
	if admitted || !answered || rec.Code != http.StatusSeeOther || strings.Contains(next, secret) {
		t.Fatalf("the link: admitted %v, answered %v, %d to %q", admitted, answered, rec.Code, next)
	}
	c := rec.Result().Cookies()
	if len(c) != 1 || c[0].Name != cookieName || c[0].Value != secret || !c[0].HttpOnly || c[0].SameSite != http.SameSiteStrictMode || c[0].Path != "/" {
		t.Fatalf("cookie = %+v", c)
	}

	// The browser sent the cookie: straight on.
	rec, _, answered = ask("GET", next, true)
	if got := rec.Header().Get("Location"); !answered || rec.Code != http.StatusSeeOther || got != "/a/b.html?x=1" {
		t.Fatalf("with the cookie: %d to %q", rec.Code, got)
	}
	// It kept the cookie back, as after a tap in another app: a page moves on.
	rec, admitted, answered = ask("GET", next, false)
	if body := rec.Body.String(); admitted || !answered || rec.Code != http.StatusOK || !strings.Contains(body, `content="0;url=/a/b.html?x=1"`) || strings.Contains(body, openParam) {
		t.Fatalf("without the cookie: %d %q", rec.Code, body)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q: the next page would get the open key", got)
	}
}

func TestAdmit_StaysOnThisSite(t *testing.T) {
	rec, _, _ := ask("GET", "//other.example/x?token="+secret, false)
	if got := rec.Header().Get("Location"); !strings.HasPrefix(got, "/other.example/x?") {
		t.Fatalf("Location = %q", got)
	}
	rec, _, _ = ask("GET", "//other.example/%22%3E%3Cb?"+openParam+"="+openKey(secret), false)
	if body := rec.Body.String(); !strings.Contains(body, `url=/other.example/%22%3E%3Cb"`) {
		t.Fatalf("page = %q", body)
	}
}

// Another site knows neither secret, so it gets no page that would turn its
// navigation into ours.
func TestAdmit_Refused(t *testing.T) {
	for _, tc := range []struct{ method, target string }{
		{"GET", "/"},
		{"GET", "/?token=wrong"},
		{"GET", "/library/edit?" + openParam + "=1"},
		{"GET", "/?" + openParam + "=" + secret},
		{"GET", "/?token=" + openKey(secret)},
		{"POST", "/?token=" + secret},
		{"POST", "/?" + openParam + "=" + openKey(secret)},
	} {
		if rec, admitted, answered := ask(tc.method, tc.target, false); admitted || answered || len(rec.Result().Cookies()) != 0 {
			t.Errorf("%s %s: admitted %v, answered %v", tc.method, tc.target, admitted, answered)
		}
	}
	if _, admitted, answered := ask("POST", "/", true); !admitted || answered {
		t.Errorf("a POST with the cookie: admitted %v, answered %v", admitted, answered)
	}
}
