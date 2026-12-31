package http

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"html/template"
	"mime"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/shared/webassets"
)

const accessCookie = "__Host-sprout-access"
const plainAccessCookie = "sprout-access"
const accessDuration = 12 * time.Hour
const accessRefreshInterval = 5 * time.Minute
const accessPath = "/_sprout/access"

var accessPage = template.Must(template.New("access").Parse(webassets.SignIn))

type wanAccess struct {
	digest     [32]byte
	sessionKey [32]byte
}

func initialPage(r *http.Request) bool {
	return r.Method == http.MethodGet && (r.URL.Path == "/" || r.URL.Path == "/index.html") &&
		strings.Contains(r.Header.Get("Accept"), "text/html")
}

func (a *wanAccess) signature(expires string) string {
	mac := hmac.New(sha256.New, a.sessionKey[:])
	_, _ = mac.Write([]byte("sprout-wan-session.v1\x00"))
	_, _ = mac.Write(a.digest[:])
	_, _ = mac.Write([]byte(expires))
	return hex.EncodeToString(mac.Sum(nil))
}

func requestIsHTTPS(r *http.Request) bool {
	return r.TLS != nil || verifiedOrigin(r) != ""
}

func expectedOrigin(r *http.Request) string {
	if origin := verifiedOrigin(r); origin != "" {
		return origin
	}
	if r.TLS != nil {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}

func (a *wanAccess) cookieDeadline(request *http.Request, now time.Time) (time.Time, bool) {
	name := accessCookie
	if !requestIsHTTPS(request) {
		name = plainAccessCookie
	}
	cookie, err := request.Cookie(name)
	if err != nil {
		return time.Time{}, false
	}
	expires, signature, ok := strings.Cut(cookie.Value, ".")
	deadline, err := strconv.ParseInt(expires, 10, 64)
	if !ok || err != nil || deadline <= now.Unix() || !hmac.Equal([]byte(signature), []byte(a.signature(expires))) {
		return time.Time{}, false
	}
	return time.Unix(deadline, 0), true
}

func (a *wanAccess) validToken(token string) bool {
	if token == "" || len(token) > 256 {
		return false
	}
	digest := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(digest[:], a.digest[:]) == 1
}

func (a *wanAccess) authorized(w http.ResponseWriter, r *http.Request, now time.Time) bool {
	deadline, haveSession := a.cookieDeadline(r, now)
	authorization, present := singleHeader(r, "Authorization")
	scheme, token, separated := strings.Cut(authorization, " ")
	bearer := present && separated && strings.EqualFold(scheme, "Bearer") && a.validToken(token)
	if !haveSession && !bearer {
		return false
	}
	if (haveSession && !deadline.After(now.Add(accessDuration-accessRefreshInterval))) ||
		(!haveSession && bearer && initialPage(r)) {
		a.setSession(w, requestIsHTTPS(r), now)
	}
	return true
}

func (a *wanAccess) setSession(w http.ResponseWriter, secure bool, now time.Time) {
	deadline := now.Add(accessDuration).Truncate(time.Second)
	expires := strconv.FormatInt(deadline.Unix(), 10)
	name := accessCookie
	if !secure {
		name = plainAccessCookie
	}
	w.Header().Set("Cache-Control", "private, no-store")
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: expires + "." + a.signature(expires), Path: "/",
		Secure: secure, HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Expires: deadline, MaxAge: int(accessDuration.Seconds()),
	})
}

func writeAccessPage(w http.ResponseWriter, status int) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = accessPage.Execute(w, status == http.StatusUnauthorized)
}

func (a *wanAccess) exchange(w http.ResponseWriter, r *http.Request, now time.Time, client netip.Addr, failures *loginFailures) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, statusCodes[http.StatusMethodNotAllowed])
		return
	}
	origin, present := singleHeader(r, "Origin")
	if !present || !strings.EqualFold(origin, expectedOrigin(r)) {
		writeError(w, http.StatusForbidden, statusCodes[http.StatusForbidden])
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/x-www-form-urlencoded" {
		writeError(w, http.StatusUnsupportedMediaType, statusCodes[http.StatusUnsupportedMediaType])
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(5 * time.Second))
	err = r.ParseForm()
	_ = controller.SetReadDeadline(time.Time{})
	if err != nil || r.URL.RawQuery != "" || r.URL.ForceQuery || len(r.PostForm) != 1 || len(r.PostForm["token"]) != 1 {
		writeError(w, http.StatusBadRequest, statusCodes[http.StatusBadRequest])
		return
	}
	valid := a.validToken(r.PostForm.Get("token"))
	if !failures.allow(client, now, valid) {
		rejectLogin(w)
		return
	}
	if !valid {
		writeAccessPage(w, http.StatusUnauthorized)
		return
	}
	a.setSession(w, requestIsHTTPS(r), now)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func removeAccessCookie(r *http.Request) {
	if len(r.Header.Values("Cookie")) == 0 {
		return
	}
	cookies := r.Cookies()
	r.Header.Del("Cookie")
	for _, cookie := range cookies {
		if cookie.Name != accessCookie && cookie.Name != plainAccessCookie {
			r.AddCookie(cookie)
		}
	}
}
