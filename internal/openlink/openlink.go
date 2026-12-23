// Package openlink turns the link handcar prints, which carries a token, into a
// cookie. The review and the run's page share it.
package openlink

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
)

// tokenParam carries the token in a printed link. openParam carries the open
// key on the one request that follows it.
const (
	tokenParam = "token"
	openParam  = "handcar_open"
)

// Admit reports whether r carries the cookie named cookie that holds token.
// When it reports answered, it wrote the response and r is done.
//
// A GET or HEAD with the token in its query gets the cookie, and a 303 to the
// same address with the open key in place of the token. The key is there because
// the cookie is SameSite=Strict: when a link is tapped in another site or app,
// the browser keeps the cookie from every request of that navigation, the
// redirected one included. So the second request goes one of two ways:
//   - With the cookie, a 303 drops the key. Redirects keep the address's #part.
//   - Without it, a small page of this origin moves on by itself. That starts a
//     navigation of our own, which carries the cookie.
//
// Only a request with the key gets that page. If any request did, another site
// could link through it and have its navigation count as ours.
func Admit(w http.ResponseWriter, r *http.Request, cookie, token string) (admitted, answered bool) {
	c, err := r.Cookie(cookie)
	has := err == nil && equal(c.Value, token)
	q := r.URL.Query()
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		switch {
		case equal(q.Get(openParam), openKey(token)):
			q.Del(openParam)
			if has {
				http.Redirect(w, r, address(r, q), http.StatusSeeOther)
			} else {
				moveOn(w, address(r, q))
			}
			return false, true
		case !has && equal(q.Get(tokenParam), token):
			http.SetCookie(w, &http.Cookie{Name: cookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			q.Del(tokenParam)
			q.Set(openParam, openKey(token))
			http.Redirect(w, r, address(r, q), http.StatusSeeOther)
			return false, true
		}
	}
	return has, false
}

// openKey is a secret of its own, made from the token, so the address that
// shows it for a moment does not show the token.
func openKey(token string) string {
	sum := sha256.Sum256([]byte("open\x00" + token))
	return hex.EncodeToString(sum[:])
}

// address is r's path with the query q. It has one leading slash: "//host/x"
// would lead off this site.
func address(r *http.Request, q url.Values) string {
	dest := "/" + strings.TrimLeft(r.URL.EscapedPath(), "/")
	if rest := q.Encode(); rest != "" {
		dest += "?" + rest
	}
	return dest
}

// moveOn answers with a page that goes to dest at once, and links to it.
func moveOn(w http.ResponseWriter, dest string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	// This page's own address holds the open key. On the --external port the
	// next page is another site's, and a Referer would hand it the key.
	w.Header().Set("Referrer-Policy", "no-referrer")
	d := html.EscapeString(dest)
	_, _ = fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><meta http-equiv="refresh" content="0;url=%s"><title>handcar</title><p><a href="%s">Open the page</a></p>`, d, d)
}

// equal compares secrets in constant time.
func equal(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
