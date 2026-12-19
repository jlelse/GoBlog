package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/pquerna/otp/totp"
	"go.goblog.app/app/pkgs/bodylimit"
	"go.goblog.app/app/pkgs/bufferpool"
	"go.goblog.app/app/pkgs/contenttype"
)

const (
	loggedInKey contextKey = "loggedIn"

	loginPath  = "/login"
	logoutPath = "/logout"
)

// Check if credentials are correct
func (a *goBlog) checkCredentials(username, password, totpPasscode string) bool {
	// Check username
	if username != a.cfg.User.Nick {
		return false
	}
	// Check password
	if pwdValid, _ := a.checkPassword(password); !pwdValid {
		return false
	}
	// Check TOTP
	if a.totpEnabled() {
		totpSecret, _ := a.getTOTPSecret()
		if !totp.Validate(totpPasscode, totpSecret) {
			return false
		}
	}
	return true
}

// Check if app passwords are correct
func (a *goBlog) checkAppPasswords(password string) bool {
	// Check database app passwords (username is ignored)
	if valid, err := a.checkAppPassword(password); err == nil && valid {
		return true
	}
	return false
}

// totpEnabled checks if TOTP is enabled
func (a *goBlog) totpEnabled() bool {
	if a.db != nil {
		if hasTOTP, err := a.hasTOTP(); err == nil && hasTOTP {
			return true
		}
	}
	return false
}

// Check if cookie is known and logged in
func (a *goBlog) checkLoginCookie(r *http.Request) bool {
	if len(r.Header["Cookie"]) == 0 {
		return false
	}
	a.initSessionStores()
	ses, err := a.loginSessions.Get(r, "l")
	if err == nil && ses != nil {
		if login, ok := ses.Values["login"]; ok && login.(bool) {
			return true
		}
	}
	return false
}

// Middleware to force login
func (a *goBlog) authMiddleware(next http.Handler) http.Handler {
	return browserForms.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Check if already logged in
		if a.isLoggedIn(r) {
			next.ServeHTTP(w, r)
			return
		}
		var oauthRedirect, oidcRedirect string
		// Parse before encoding consumes the body. Login replays the POST and its redirect.
		if r.Method == http.MethodPost && r.URL.Path == oauthAuthorizePath && w.Header().Get(cspHeader) != "" {
			if err := r.ParseForm(); err != nil { //nolint:gosec
				a.serveError(w, r, "Invalid authorization form", http.StatusBadRequest)
				return
			}
			redirectURI := r.Form.Get("redirect_uri")
			if redirectURI != "" && a.getOAuthApp(r.Form.Get("client_id"), redirectURI) == nil {
				oauthRedirect = redirectURI
			}
		}
		// Encode original request
		headerBuffer, bodyBuffer := bufferpool.Get(), bufferpool.Get()
		defer bufferpool.Put(headerBuffer, bodyBuffer)
		// Encode headers
		headerEncoder := base64.NewEncoder(base64.StdEncoding, headerBuffer)
		_ = json.NewEncoder(headerEncoder).Encode(r.Header)
		_ = headerEncoder.Close()
		// Encode body
		bodyEncoder := base64.NewEncoder(base64.StdEncoding, bodyBuffer)
		limit := 3 * bodylimit.MB
		written, _ := io.Copy(bodyEncoder, io.LimitReader(r.Body, limit))
		if written == 0 {
			// Maybe it's a form
			_ = r.ParseForm() //nolint:gosec
			// Encode form
			sw, _ := io.WriteString(bodyEncoder, r.Form.Encode())
			written = int64(sw)
		}
		bodyEncoder.Close()
		if written >= limit {
			a.serveError(w, r, "Request body too large, first login", http.StatusRequestEntityTooLarge)
			return
		}
		// Render login form
		w.Header().Set(cacheControl, "no-store,max-age=0")
		w.Header().Set("X-Robots-Tag", "noindex")
		if client := a.getOIDCClientForRequest(r); client != nil {
			oidcRedirect = client.config.Endpoint.AuthURL
		}
		a.allowFormRedirects(w, oauthRedirect, oidcRedirect)
		a.render(w, r, a.renderLogin, &renderData{
			Data: &loginRenderData{
				loginMethod:  r.Method,
				loginHeaders: headerBuffer.String(),
				loginBody:    bodyBuffer.String(),
				totp:         a.totpEnabled(),
			},
		})
	}))
}

// Middleware to check if the request is a login request
func (a *goBlog) checkIsLogin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if !a.checkLogin(rw, r) {
			next.ServeHTTP(rw, r)
		}
	})
}

// Checks login and returns true if it already served an error
func (a *goBlog) checkLogin(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	if !strings.Contains(r.Header.Get(contentType), contenttype.WWWForm) {
		return false
	}
	action := r.PostFormValue("loginaction") //nolint:gosec
	if action != "" && browserForms.Check(r) != nil {
		a.serveError(w, r, "", http.StatusForbidden)
		return true
	}
	switch action {
	case "login":
		return a.checkCredentialsLogin(w, r)
	case "restore":
		return a.restoreOriginalRequest(w, r)
	}
	return false
}

// Checks credentials and starts a login session
func (a *goBlog) checkCredentialsLogin(w http.ResponseWriter, r *http.Request) bool {
	// Check credential
	if !a.checkCredentials(r.FormValue("username"), r.FormValue("password"), r.FormValue("token")) { //nolint:gosec
		a.serveError(w, r, "Incorrect credentials", http.StatusUnauthorized)
		return true
	}
	// Cookie
	if a.startLoginSession(w, r) {
		return true
	}
	// Serve original request
	a.prepareAndServeOriginalRequest(w, r, r.URL.RequestURI())
	return true
}

// Restores the original request after the OIDC flow finished in a popup.
// Requires an existing login session that was created by the popup.
func (a *goBlog) restoreOriginalRequest(w http.ResponseWriter, r *http.Request) bool {
	if !a.checkLoginCookie(r) {
		a.serveError(w, r, "", http.StatusUnauthorized)
		return true
	}
	// Serve original request
	a.prepareAndServeOriginalRequest(w, r, r.URL.RequestURI())
	return true
}

// startLoginSession saves a fresh login session cookie. Returns true if there was an error.
func (a *goBlog) startLoginSession(w http.ResponseWriter, r *http.Request) bool {
	a.initSessionStores()
	ses, err := a.loginSessions.Get(r, "l")
	if err != nil {
		a.error("Failed to get login session", "err", err)
		a.serveError(w, r, "", http.StatusInternalServerError)
		return true
	}
	ses.Values["login"] = true
	err = a.loginSessions.Save(r, w, ses)
	if err != nil {
		a.error("Failed to save login session", "err", err)
		a.serveError(w, r, "", http.StatusInternalServerError)
		return true
	}
	return false
}

func (a *goBlog) isLoggedIn(r *http.Request) bool {
	// Check if context key already set
	if loggedIn, ok := r.Context().Value(loggedInKey).(bool); ok {
		return loggedIn
	}
	// Check app passwords
	if _, password, ok := r.BasicAuth(); ok && a.checkAppPasswords(password) {
		setLoggedIn(r, true)
		return true
	}
	// Check session cookie
	if a.checkLoginCookie(r) {
		setLoggedIn(r, true)
		return true
	}
	// Not logged in
	return false
}

// Set request context value
func setLoggedIn(r *http.Request, loggedIn bool) {
	// Overwrite the value of r (r is a pointer)
	(*r) = *(r.WithContext(context.WithValue(r.Context(), loggedInKey, loggedIn)))
}

// HandlerFunc to redirect to home after login
// Need to set auth middleware!
func serveLogin(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/", http.StatusFound)
}

// HandlerFunc to delete login session and cookie
func (a *goBlog) serveLogout(w http.ResponseWriter, r *http.Request) {
	a.initSessionStores()
	if ses, err := a.loginSessions.Get(r, "l"); err == nil && ses != nil {
		_ = a.loginSessions.Delete(r, w, ses)
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

func (a *goBlog) prepareAndServeOriginalRequest(w http.ResponseWriter, r *http.Request, originalURL string) {
	// Prepare original request
	bodyDecoder := base64.NewDecoder(base64.StdEncoding, strings.NewReader(r.PostFormValue("loginbody")))           //nolint:gosec
	origReq, _ := http.NewRequestWithContext(r.Context(), r.PostFormValue("loginmethod"), originalURL, bodyDecoder) //nolint:gosec
	origReq.Host = r.Host
	headerDecoder := base64.NewDecoder(base64.StdEncoding, strings.NewReader(r.PostFormValue("loginheaders"))) //nolint:gosec
	_ = json.NewDecoder(headerDecoder).Decode(&origReq.Header)
	// Serve original request
	setLoggedIn(origReq, true)
	a.getRouter().ServeHTTP(w, origReq)
}

func (a *goBlog) getDefaultPostStates(r *http.Request) (status []postStatus, visibility []postVisibility) {
	if a.isLoggedIn(r) {
		status = []postStatus{statusPublished}
		visibility = []postVisibility{visibilityPublic, visibilityUnlisted, visibilityPrivate}
	} else {
		status = []postStatus{statusPublished}
		visibility = []postVisibility{visibilityPublic}
	}
	return
}
