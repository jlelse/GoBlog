package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/contenttype"
	"go.goblog.app/app/pkgs/mocksmtp"
)

func Test_contact(t *testing.T) {
	// Start the SMTP server
	port, rd, cancel, err := mocksmtp.StartMockSMTPServer()
	require.NoError(t, err)
	defer cancel()

	// Init everything
	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Blogs = map[string]*configBlog{
		"en": {
			Lang: "en",
			// Config for contact
			Contact: &configContact{
				Enabled:      true,
				SMTPPort:     port,
				SMTPHost:     "127.0.0.1",
				SMTPUser:     "user",
				SMTPPassword: "pass",
				EmailTo:      "to@example.org",
				EmailFrom:    "from@example.org",
				EmailSubject: "Neue Kontaktnachricht",
			},
		},
	}
	app.cfg.DefaultBlog = "en"

	_ = app.initConfig(false)
	_ = app.initTemplateStrings()

	// Make contact form request
	rec := httptest.NewRecorder()
	data := url.Values{}
	data.Add("name", "Test <User>")
	data.Add("email", "test@example.net")
	data.Add("website", "https://test.example.com/?a=1&copy=2")
	data.Add("message", "This is a test contact message with x<y")
	req := httptest.NewRequest(http.MethodPost, "/contact", strings.NewReader(data.Encode()))
	req.Header.Add(contentType, contenttype.WWWForm)
	app.sendContactSubmission(rec, req.WithContext(context.WithValue(req.Context(), blogKey, "en")))
	require.Equal(t, http.StatusOK, rec.Code)

	// Wait until the mail was sent
	var values mocksmtp.Snapshot
	require.Eventually(t, func() bool {
		values = rd.Snapshot()
		return len(values.Datas) == 1
	}, 5*time.Second, 10*time.Millisecond)

	// Check sent mail
	assert.Contains(t, values.Usernames, "user")
	assert.Contains(t, values.Passwords, "pass")
	assert.Contains(t, values.Froms, "from@example.org")
	assert.Contains(t, values.Rcpts, "to@example.org")
	assert.Contains(t, string(values.Datas[0]), "This is a test contact message with x<y")
	assert.Contains(t, string(values.Datas[0]), "test@example.net")
	// "=" is quoted-printable encoded in the mail body
	assert.Contains(t, string(values.Datas[0]), "https://test.example.com/?a=3D1&copy=3D2")
	assert.Contains(t, string(values.Datas[0]), "Test <User>")
	assert.Contains(t, string(values.Datas[0]), "Neue Kontaktnachricht")
}
