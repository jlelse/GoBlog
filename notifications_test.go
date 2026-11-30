package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNotificationURLs(t *testing.T) {
	var mu sync.Mutex
	bodies := make(map[string]string)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies[r.URL.Path] = string(body)
		mu.Unlock()
		if r.URL.Path == "/failed" {
			http.Error(w, "provider unavailable", http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer server.Close()

	cfg := createDefaultTestConfig(t)
	cfg.Notifications = &configNotifications{
		URLs: []string{
			"generic+" + server.URL + "/failed",
			"generic+" + server.URL + "/webhook?template=json",
		},
		Ntfy: &configNtfy{Enabled: true, Server: server.URL, Topic: "legacy"},
	}
	app := &goBlog{cfg: cfg, httpClient: server.Client()}
	require.NoError(t, app.initConfig(false))
	t.Cleanup(app.shutdown.ShutdownAndWait)
	require.Nil(t, app.notificationSender)
	require.NoError(t, app.initNotificationURLs())

	app.sendNotification("hello providers")

	mu.Lock()
	assert.Equal(t, "hello providers", bodies["/failed"])
	assert.JSONEq(t, `{"message":"hello providers"}`, bodies["/webhook"])
	assert.Equal(t, "hello providers", bodies["/legacy"])
	mu.Unlock()

	saved, err := app.db.getNotifications(&notificationsRequestConfig{})
	require.NoError(t, err)
	require.Len(t, saved, 1)
	assert.Equal(t, "hello providers", saved[0].Text)
}

func TestInitNotificationURLsRejectsInvalidConfig(t *testing.T) {
	app := &goBlog{cfg: &config{Notifications: &configNotifications{URLs: []string{
		"generic+https://example.com/webhook",
		"unsupported://secret@localhost",
	}}}}
	err := app.initNotificationURLs()
	require.ErrorContains(t, err, "notifications.urls entry 2")
	assert.NotContains(t, err.Error(), "secret")
	assert.Nil(t, app.notificationSender)
}

func TestInitNotificationURLsReportsLegacyValidationError(t *testing.T) {
	app := &goBlog{cfg: &config{Notifications: &configNotifications{
		Ntfy: &configNtfy{Enabled: true, Topic: "invalid topic"},
	}}}
	err := app.initNotificationURLs()
	require.ErrorContains(t, err, "notifications.ntfy")
	require.ErrorContains(t, err, "invalid topic")
	assert.Nil(t, app.notificationSender)
}

func TestNotificationDatabase(t *testing.T) {
	is := assert.New(t)
	must := require.New(t)
	app := &goBlog{cfg: createDefaultTestConfig(t)}
	must.NoError(app.initConfig(false))
	t.Cleanup(app.shutdown.ShutdownAndWait)
	db := app.db
	must.NotNil(db)

	app.cfg.Notifications = nil
	must.NoError(app.initNotificationURLs())
	is.Nil(app.notificationSender)
	app.sendNotification("test1")

	// Ensure it can be retrieved
	got, err := db.getNotifications(&notificationsRequestConfig{})
	must.NoError(err)
	is.Len(got, 1)
	is.Equal("test1", got[0].Text)

	// Insert a second notification
	n2 := &notification{Time: time.Now().Add(1 * time.Minute).Unix(), Text: "test2"}
	must.NoError(db.saveNotification(n2))

	// Count without limits
	cnt, err := db.countNotifications(&notificationsRequestConfig{})
	must.NoError(err)
	is.Equal(2, cnt)

	// Count with limit/offset via buildNotificationsQuery path
	q, args := buildNotificationsQuery(&notificationsRequestConfig{limit: 1, offset: 1})
	// Query should contain limit/offset and args length should be 2
	is.Contains(q, "limit @limit offset @offset")
	is.Len(args, 2)

	// Delete first notification by id
	list, err := db.getNotifications(&notificationsRequestConfig{})
	must.NoError(err)
	must.Len(list, 2)
	idToDelete := list[0].ID
	must.NoError(db.deleteNotification(idToDelete))

	cnt, err = db.countNotifications(&notificationsRequestConfig{})
	must.NoError(err)
	is.Equal(1, cnt)

	// Delete all
	must.NoError(db.deleteAllNotifications())
	cnt, err = db.countNotifications(&notificationsRequestConfig{})
	must.NoError(err)
	is.Equal(0, cnt)
}
