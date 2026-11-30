package main

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/nicholas-fedor/shoutrrr/pkg/services/chat/telegram"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testTelegramToken = "123456789:test_token"

func readTelegramPayload(t *testing.T, req *http.Request) telegram.SendMessagePayload {
	t.Helper()
	require.NotNil(t, req)
	require.Equal(t, http.MethodPost, req.Method)
	body, err := req.GetBody()
	require.NoError(t, err)
	defer body.Close()
	var payload telegram.SendMessagePayload
	require.NoError(t, json.NewDecoder(body).Decode(&payload))
	return payload
}

func Test_configTelegram_enabled(t *testing.T) {
	assert.False(t, (&configTelegram{}).enabled())
	var tg *configTelegram
	assert.False(t, tg.enabled())

	assert.False(t, (&configTelegram{Enabled: true}).enabled())
	assert.False(t, (&configTelegram{Enabled: true, ChatID: "abc"}).enabled())
	assert.False(t, (&configTelegram{Enabled: true, BotToken: "abc"}).enabled())

	assert.True(t, (&configTelegram{Enabled: true, ChatID: "abc", BotToken: "abc"}).enabled())
}

func TestTelegramNotificationURL(t *testing.T) {
	legacy := &configTelegram{Enabled: true, ChatID: "@channel", BotToken: testTelegramToken}
	u, err := legacy.notificationURL()
	require.NoError(t, err)
	var service telegram.Service
	require.NoError(t, service.Initialize(u, nil))
	cfg := service.GetConfig()
	assert.Equal(t, legacy.BotToken, cfg.Token)
	assert.Equal(t, []string{legacy.ChatID}, cfg.Chats)
	assert.True(t, cfg.Notification)
	assert.True(t, cfg.Preview)
}

func TestTelegramNotification(t *testing.T) {
	fakeClient := newFakeHttpClient()
	fakeClient.setFakeResponse(http.StatusOK, `{"ok":true,"result":{"message_id":123,"chat":{"id":999}}}`)

	cfg := createDefaultTestConfig(t)
	cfg.Notifications = &configNotifications{Telegram: &configTelegram{
		Enabled:  true,
		BotToken: testTelegramToken,
		ChatID:   "999",
	}}
	app := &goBlog{cfg: cfg, httpClient: fakeClient.Client}
	require.NoError(t, app.initConfig(false))
	t.Cleanup(app.shutdown.ShutdownAndWait)
	require.NoError(t, app.initNotificationURLs())

	app.sendNotification("hello tg")

	payload := readTelegramPayload(t, fakeClient.req)
	assert.Equal(t, "/bot"+testTelegramToken+"/sendMessage", fakeClient.req.URL.Path)
	assert.Equal(t, "999", payload.ID)
	assert.Equal(t, "hello tg", payload.Text)
	assert.Empty(t, payload.ParseMode)
	assert.False(t, payload.DisableNotification)
}

func TestTelegramPostRequest(t *testing.T) {
	fakeClient := newFakeHttpClient()
	app := &goBlog{httpClient: fakeClient.Client}
	tg := &configTelegram{Enabled: true, ChatID: "1", BotToken: testTelegramToken}

	fakeClient.setFakeResponse(http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: message is not modified: specified new message content and reply markup are exactly the same"}`)
	require.NoError(t, app.telegramPostRequest(tg, "editMessageText", map[string]any{}, nil))

	fakeClient.setFakeResponse(http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: message to delete not found"}`)
	require.NoError(t, app.telegramPostRequest(tg, "deleteMessage", map[string]any{}, nil))

	fakeClient.setFakeResponse(http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`)
	require.ErrorContains(t, app.telegramPostRequest(tg, "deleteMessage", map[string]any{}, nil), "chat not found")
}

func TestTelegramPostHTML(t *testing.T) {
	expected := "Title\n\n<a href=\"https://example.com/s/1\">https://example.com/s/1</a>"
	if got := telegramPostHTML("Title", "https://example.com/s/1"); got != expected {
		t.Errorf("Wrong result, got: %v", got)
	}
}

func Test_goBlog_initTelegram(t *testing.T) {
	app := &goBlog{
		pPostHooks: []postHookFunc{},
	}

	app.initTelegram()

	if len(app.pPostHooks) != 1 {
		t.Error("Hook not registered")
	}
}

func Test_telegram(t *testing.T) {
	t.Run("Publish, edit, delete and restore a post", func(t *testing.T) {
		fakeClient := newFakeHttpClient()
		fakeClient.setHandler(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{"ok":true,"result":{"message_id":123,"from":{"id":123456789,"is_bot":true,"first_name":"Test","username":"testbot"},"chat":{"id":123456789,"first_name":"Test","username":"testbot"},"date":1564181818,"text":"Message"}}`))
		}))

		cfg := createDefaultTestConfig(t)
		cfg.Blogs = map[string]*configBlog{
			"en": createDefaultBlog(),
		}
		cfg.Blogs["en"].Telegram = &configTelegram{
			Enabled:  true,
			ChatID:   "chatid",
			BotToken: testTelegramToken,
		}

		app := &goBlog{
			cfg:        cfg,
			httpClient: fakeClient.Client,
		}
		require.NoError(t, app.initConfig(false))

		app.initTelegram()

		p := &post{
			Path:          "/test",
			RenderedTitle: "Title",
			Published:     time.Now().Format(time.RFC3339),
			Section:       "test",
			Blog:          "en",
			Status:        statusPublished,
			Visibility:    visibilityPublic,
		}

		require.NoError(t, app.db.savePost(p, &postCreationOptions{isNew: true}))
		app.pPostHooks[0](p)

		payload := readTelegramPayload(t, fakeClient.req)
		assert.Equal(t, "/bot"+testTelegramToken+"/sendMessage", fakeClient.req.URL.Path)
		assert.Equal(t, "chatid", payload.ID)
		assert.Equal(t, "HTML", payload.ParseMode)
		assert.Equal(t, "Title\n\n<a href=\"http://localhost:8080/s/1\">http://localhost:8080/s/1</a>", payload.Text)
		assert.False(t, payload.DisableNotification)

		stored, err := app.getPost(p.Path)
		require.NoError(t, err)
		assert.Equal(t, "123456789", stored.firstParameter(telegramChatParam))
		assert.Equal(t, "123", stored.firstParameter(telegramMsgParam))

		stored.RenderedTitle = "Updated title"
		app.pUpdateHooks[0](stored)
		payload = readTelegramPayload(t, fakeClient.req)
		assert.Equal(t, "/bot"+testTelegramToken+"/editMessageText", fakeClient.req.URL.Path)
		assert.Equal(t, "123456789", payload.ID)
		assert.Equal(t, int64(123), payload.MessageID)
		assert.Equal(t, "HTML", payload.ParseMode)
		assert.Contains(t, payload.Text, "Updated title\n\n<a href=")

		fakeClient.setFakeResponse(http.StatusBadRequest, `{"ok":false,"description":"delete failed"}`)
		app.pDeleteHooks[0](stored)
		stored, err = app.getPost(p.Path)
		require.NoError(t, err)
		require.Equal(t, "123456789", stored.firstParameter(telegramChatParam))
		require.Equal(t, "123", stored.firstParameter(telegramMsgParam))

		fakeClient.setFakeResponse(http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: message to delete not found"}`)
		app.pDeleteHooks[0](stored)
		payload = readTelegramPayload(t, fakeClient.req)
		assert.Equal(t, "/bot"+testTelegramToken+"/deleteMessage", fakeClient.req.URL.Path)
		assert.Equal(t, "123456789", payload.ID)
		assert.Equal(t, int64(123), payload.MessageID)

		stored, err = app.getPost(p.Path)
		require.NoError(t, err)
		assert.Empty(t, stored.firstParameter(telegramChatParam))
		assert.Empty(t, stored.firstParameter(telegramMsgParam))

		fakeClient.setFakeResponse(http.StatusOK, `{"ok":true,"result":{"message_id":456,"chat":{"id":123456789}}}`)
		app.pUndeleteHooks[0](stored)
		payload = readTelegramPayload(t, fakeClient.req)
		assert.Equal(t, "/bot"+testTelegramToken+"/sendMessage", fakeClient.req.URL.Path)
		assert.True(t, payload.DisableNotification)
		stored, err = app.getPost(p.Path)
		require.NoError(t, err)
		assert.Equal(t, "456", stored.firstParameter(telegramMsgParam))

		fakeClient.setFakeResponse(http.StatusOK, `{"ok":true,"result":true}`)
		app.pDeleteHooks[0](stored)
		stored, err = app.getPost(p.Path)
		require.NoError(t, err)
		assert.Empty(t, stored.firstParameter(telegramChatParam))
		assert.Empty(t, stored.firstParameter(telegramMsgParam))
	})

	t.Run("Telegram disabled", func(t *testing.T) {
		fakeClient := newFakeHttpClient()

		app := &goBlog{
			cfg:        createDefaultTestConfig(t),
			httpClient: fakeClient.Client,
		}

		_ = app.initConfig(false)

		app.initTelegram()

		app.postPostHooks(&post{
			Path: "/test",
			Parameters: map[string][]string{
				"title": {"Title"},
			},
			Published:  time.Now().String(),
			Section:    "test",
			Blog:       "default",
			Status:     statusPublished,
			Visibility: visibilityPublic,
		})

		assert.Nil(t, fakeClient.req)
	})
}
