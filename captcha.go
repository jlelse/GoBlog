package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dchest/captcha"
	"go.goblog.app/app/pkgs/bodylimit"
	"go.goblog.app/app/pkgs/bufferpool"
	"go.goblog.app/app/pkgs/contenttype"
)

const captchaSolvedKey contextKey = "captchaSolved"

var captchaStore = captcha.NewMemoryStore(100, 10*time.Minute)

func init() {
	captcha.SetCustomStore(captchaStore)
}

func (a *goBlog) captchaMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Check if captcha already solved
		if solved, ok := r.Context().Value(captchaSolvedKey).(bool); ok && solved {
			next.ServeHTTP(w, r)
			return
		}
		// Check session
		a.initSessionStores()
		ses, err := a.captchaSessions.Get(r, "c")
		if err != nil {
			a.error("Failed to get captcha session", "err", err)
			a.serveError(w, r, "", http.StatusInternalServerError)
			return
		}
		if captchaVal, ok := ses.Values["captcha"]; ok && captchaVal == true {
			// Captcha already solved
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), captchaSolvedKey, true)))
			return
		}
		// Get captcha ID
		captchaID := ""
		if sesCaptchaID, ok := ses.Values["captchaid"]; ok {
			// Already has a captcha ID
			ci := sesCaptchaID.(string)
			if captcha.Reload(ci) {
				captchaID = ci
			}
		}
		if captchaID == "" {
			captchaID = captcha.New()
			ses.Values["captchaid"] = captchaID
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
			written = int64(noError(io.WriteString(bodyEncoder, r.Form.Encode())))
		}
		_ = bodyEncoder.Close()
		if written >= limit {
			a.serveError(w, r, "Request body too large, first login", http.StatusRequestEntityTooLarge)
			return
		}
		// Render captcha
		_ = ses.Save(r, w)
		w.Header().Set(cacheControl, "no-store,max-age=0")
		a.renderWithStatusCode(w, r, http.StatusUnauthorized, a.renderCaptcha, &renderData{
			Data: &captchaRenderData{
				captchaMethod:  r.Method,
				captchaHeaders: headerBuffer.String(),
				captchaBody:    bodyBuffer.String(),
				captchaID:      captchaID,
			},
		})
	})
}

func (a *goBlog) checkIsCaptcha(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if !a.checkCaptcha(rw, r) {
			next.ServeHTTP(rw, r)
		}
	})
}

func (a *goBlog) checkCaptcha(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	if !strings.Contains(r.Header.Get(contentType), contenttype.WWWForm) {
		return false
	}
	if r.PostFormValue("captchaaction") != "captcha" { //nolint:gosec
		return false
	}
	if browserForms.Check(r) != nil {
		a.serveError(w, r, "", http.StatusForbidden)
		return true
	}
	// Prepare original request
	bodyDecoder := base64.NewDecoder(base64.StdEncoding, strings.NewReader(r.PostFormValue("captchabody")))                  //nolint:gosec
	origReq, _ := http.NewRequestWithContext(r.Context(), r.PostFormValue("captchamethod"), r.URL.RequestURI(), bodyDecoder) //nolint:gosec
	origReq.Host = r.Host
	headerDecoder := base64.NewDecoder(base64.StdEncoding, strings.NewReader(r.PostFormValue("captchaheaders"))) //nolint:gosec
	_ = json.NewDecoder(headerDecoder).Decode(&origReq.Header)
	// Get session
	a.initSessionStores()
	ses, err := a.captchaSessions.Get(r, "c")
	if err != nil {
		a.error("Failed to get captcha session", "err", err)
		a.serveError(w, r, "", http.StatusInternalServerError)
		return true
	}
	// Check if session contains a captchaID and if captcha is solved
	if sesCaptchaID, ok := ses.Values["captchaid"]; ok && captcha.VerifyString(sesCaptchaID.(string), r.PostFormValue("digits")) { //nolint:gosec
		ses.Values["captcha"] = true
		err = a.captchaSessions.Save(r, w, ses)
		if err != nil {
			a.error("Failed to save captcha session", "err", err)
			a.serveError(w, r, "", http.StatusInternalServerError)
			return true
		}
		origReq = origReq.WithContext(context.WithValue(origReq.Context(), captchaSolvedKey, true))
	}
	// Copy captcha cookie to original request
	if captchaCookie, err := r.Cookie("c"); err == nil {
		origReq.AddCookie(captchaCookie)
	}
	// Serve original request
	a.getRouter().ServeHTTP(w, origReq)
	return true
}
