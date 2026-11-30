package main

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/nicholas-fedor/shoutrrr/pkg/services/chat/telegram"
	"github.com/nicholas-fedor/shoutrrr/pkg/util/jsonclient"
)

func (a *goBlog) initTelegram() {
	a.pPostHooks = append(a.pPostHooks, func(p *post) { a.tgPost(p, false) })
	a.pUpdateHooks = append(a.pUpdateHooks, a.tgUpdate)
	a.pDeleteHooks = append(a.pDeleteHooks, a.tgDelete)
	a.pUndeleteHooks = append(a.pUndeleteHooks, func(p *post) { a.tgPost(p, true) })
}

func (tg *configTelegram) enabled() bool {
	return tg != nil && tg.Enabled && tg.BotToken != "" && tg.ChatID != ""
}

func (tg *configTelegram) notificationURL() (*url.URL, error) {
	if !tg.enabled() {
		return nil, nil
	}
	config := telegram.Config{Token: tg.BotToken, Chats: []string{tg.ChatID}, Preview: true, Notification: true}
	return config.GetURL(), nil
}

const (
	telegramChatParam = "telegramchat"
	telegramMsgParam  = "telegrammsg"
)

func (a *goBlog) tgPost(p *post, silent bool) {
	tg := a.getBlogFromPost(p).Telegram
	if !tg.enabled() || !p.isPublicPublishedSectionPost() {
		return
	}
	tgChat := p.firstParameter(telegramChatParam)
	tgMsg := p.firstParameter(telegramMsgParam)
	if tgChat != "" && tgMsg != "" {
		return
	}
	var sent telegram.Message
	payload := telegram.SendMessagePayload{
		ID:                  tg.ChatID,
		Text:                telegramPostHTML(p.RenderedTitle, a.shortPostURL(p)),
		ParseMode:           "HTML",
		DisableNotification: silent,
	}
	if err := a.telegramPostRequest(tg, "sendMessage", payload, &sent); err != nil {
		a.error("Failed to send post to Telegram", "err", err)
		return
	}
	if sent.Chat == nil || sent.Chat.ID == 0 || sent.MessageID == 0 {
		a.error("Telegram sendMessage response is missing chat or message ID")
		return
	}
	if err := a.db.replacePostParams(p.Path, map[string][]string{
		telegramChatParam: {strconv.FormatInt(sent.Chat.ID, 10)},
		telegramMsgParam:  {strconv.FormatInt(sent.MessageID, 10)},
	}); err != nil {
		a.error("Failed to save Telegram message IDs", "err", err)
	}
}

func (a *goBlog) tgUpdate(p *post) {
	tg := a.getBlogFromPost(p).Telegram
	if !tg.enabled() {
		return
	}
	tgChat := p.firstParameter(telegramChatParam)
	tgMsg := p.firstParameter(telegramMsgParam)
	if tgChat == "" || tgMsg == "" {
		return
	}
	payload := map[string]any{
		"chat_id":    tgChat,
		"message_id": json.Number(tgMsg),
		"text":       telegramPostHTML(p.RenderedTitle, a.shortPostURL(p)),
		"parse_mode": "HTML",
	}
	if err := a.telegramPostRequest(tg, "editMessageText", payload, nil); err != nil {
		a.error("Failed to send update to Telegram", "err", err)
	}
}

func (a *goBlog) tgDelete(p *post) {
	tg := a.getBlogFromPost(p).Telegram
	if !tg.enabled() {
		return
	}
	tgChat := p.firstParameter(telegramChatParam)
	tgMsg := p.firstParameter(telegramMsgParam)
	if tgChat == "" || tgMsg == "" {
		return
	}
	payload := map[string]any{"chat_id": tgChat, "message_id": json.Number(tgMsg)}
	if err := a.telegramPostRequest(tg, "deleteMessage", payload, nil); err != nil {
		a.error("Failed to delete Telegram message", "err", err)
		return
	}
	if err := a.db.replacePostParams(p.Path, map[string][]string{telegramChatParam: nil, telegramMsgParam: nil}); err != nil {
		a.error("Failed to remove Telegram message IDs", "err", err)
	}
}

func telegramPostHTML(title, shortURL string) string {
	link := html.EscapeString(shortURL)
	message := `<a href="` + link + `">` + link + `</a>`
	if title == "" {
		return message
	}
	return html.EscapeString(title) + "\n\n" + message
}

// Cross-posts need the sendMessage result and the edit/delete Bot API methods.
func (a *goBlog) telegramPostRequest(tg *configTelegram, method string, payload, result any) error {
	if !telegram.IsTokenValid(tg.BotToken) {
		return telegram.ErrInvalidToken
	}
	response := struct {
		OK          bool   `json:"ok"`
		ErrorCode   int    `json:"error_code"`
		Description string `json:"description"`
		Result      any    `json:"result"`
	}{Result: result}
	endpoint := "https://api.telegram.org/bot" + tg.BotToken + "/" + method
	client := jsonclient.NewWithHTTPClient(a.httpClient)
	err := client.Post(endpoint, payload, &response)
	if err != nil && !client.ErrorResponse(err, &response) {
		return err
	}
	if response.OK {
		return nil
	}
	if response.ErrorCode == http.StatusBadRequest {
		switch {
		case method == "deleteMessage" && strings.HasPrefix(response.Description, "Bad Request: message to delete not found"):
			return nil
		case method == "editMessageText" && strings.HasPrefix(response.Description, "Bad Request: message is not modified"):
			return nil
		}
	}
	if response.Description == "" {
		if err != nil {
			return err
		}
		return telegram.ErrUnexpectedResponse
	}
	return fmt.Errorf("error from Telegram API: %s", response.Description)
}
