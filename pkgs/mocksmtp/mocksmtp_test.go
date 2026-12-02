package mocksmtp

import (
	"fmt"
	"net/smtp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_mocksmtp(t *testing.T) {
	// Start mock SMTP server
	port, rd, cancel, err := StartMockSMTPServer()
	require.NoError(t, err)
	defer cancel()

	// Send mail
	err = smtp.SendMail(
		fmt.Sprintf("127.0.0.1:%d", port),
		smtp.PlainAuth("", "user", "pass", "127.0.0.1"),
		"admin@example.com",
		[]string{"user@example.com"},
		[]byte("From: admin@example.com\nTo: user@example.com\nSubject: Test\nMIME-version: 1.0\nContent-Type: text/html; charset=\"UTF-8\"\n\nThis is a test mail."),
	)
	require.NoError(t, err)

	// Get received data
	values := rd.Snapshot()
	assert.Contains(t, values.Froms, "admin@example.com")
	assert.Contains(t, values.Rcpts, "user@example.com")
	assert.Contains(t, values.Usernames, "user")
	assert.Contains(t, values.Passwords, "pass")
	if assert.Len(t, values.Datas, 1) {
		assert.Contains(t, string(values.Datas[0]), "This is a test mail")
	}
}
