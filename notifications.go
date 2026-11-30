package main

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"sync"
	"time"

	"github.com/nicholas-fedor/shoutrrr/pkg/router"
	"github.com/nicholas-fedor/shoutrrr/pkg/types"
	"github.com/vcraescu/go-paginator/v2"
	"go.goblog.app/app/pkgs/bufferpool"
)

const notificationsPath = "/notifications"

type notification struct {
	ID   int
	Time int64
	Text string
}

func (a *goBlog) initNotificationURLs() error {
	cfg := a.cfg.Notifications
	if cfg == nil || (len(cfg.URLs) == 0 && !cfg.Ntfy.enabled() && !cfg.Telegram.enabled() && !cfg.Matrix.enabled()) {
		return nil
	}
	sender, err := router.NewWithOptions(nil, types.SenderOptions{HTTPClient: a.httpClient})
	if err != nil {
		return fmt.Errorf("initialize notification sender: %w", err)
	}
	for i, serviceURL := range cfg.URLs {
		if err := sender.AddService(serviceURL); err != nil {
			// Service URLs and validation errors can contain credentials.
			return fmt.Errorf("invalid or unsupported Shoutrrr URL in notifications.urls entry %d", i+1)
		}
	}
	for _, provider := range []struct {
		name string
		url  func() (*url.URL, error)
	}{
		{"ntfy", cfg.Ntfy.notificationURL},
		{"telegram", cfg.Telegram.notificationURL},
		{"matrix", cfg.Matrix.notificationURL},
	} {
		serviceURL, err := provider.url()
		if err != nil {
			return fmt.Errorf("notifications.%s: %w", provider.name, err)
		}
		if serviceURL != nil {
			if err := sender.AddService(serviceURL.String()); err != nil {
				return fmt.Errorf("notifications.%s: %w", provider.name, err)
			}
		}
	}
	a.notificationSender = sender
	a.shutdown.Add(func() {
		if err := sender.Close(); err != nil {
			a.error("Failed to close notification sender", "err", err)
		}
	})
	return nil
}

func (a *goBlog) sendNotification(text string) {
	n := &notification{
		Time: time.Now().Unix(),
		Text: text,
	}
	if err := a.db.saveNotification(n); err != nil {
		a.error("Failed to save notification", "err", err)
	}
	if sender := a.notificationSender; sender != nil {
		if err := errors.Join(sender.Send(n.Text, nil)...); err != nil {
			a.error("Failed to send notification", "err", err)
		}
	}
}

func (db *database) saveNotification(n *notification) error {
	if _, err := db.Exec("insert into notifications (time, text) values (@time, @text)", sql.Named("time", n.Time), sql.Named("text", n.Text)); err != nil {
		return err
	}
	return nil
}

func (db *database) deleteNotification(id int) error {
	_, err := db.Exec("delete from notifications where id = @id", sql.Named("id", id))
	return err
}

func (db *database) deleteAllNotifications() error {
	_, err := db.Exec("delete from notifications")
	return err
}

type notificationsRequestConfig struct {
	offset, limit int
}

func buildNotificationsQuery(config *notificationsRequestConfig) (query string, args []any) {
	queryBuilder := bufferpool.Get()
	defer bufferpool.Put(queryBuilder)
	queryBuilder.WriteString("select id, time, text from notifications order by id desc")
	if config.limit != 0 || config.offset != 0 {
		queryBuilder.WriteString(" limit @limit offset @offset")
		args = append(args, sql.Named("limit", config.limit), sql.Named("offset", config.offset))
	}
	return queryBuilder.String(), args
}

func (db *database) getNotifications(config *notificationsRequestConfig) ([]*notification, error) {
	notifications := []*notification{}
	query, args := buildNotificationsQuery(config)
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		n := &notification{}
		err = rows.Scan(&n.ID, &n.Time, &n.Text)
		if err != nil {
			return nil, err
		}
		notifications = append(notifications, n)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return notifications, nil
}

func (db *database) countNotifications(config *notificationsRequestConfig) (count int, err error) {
	query, params := buildNotificationsQuery(config)
	query = "select count(*) from (" + query + ")"
	row, err := db.QueryRow(query, params...)
	if err != nil {
		return
	}
	err = row.Scan(&count)
	return
}

type notificationsPaginationAdapter struct {
	config  *notificationsRequestConfig
	getNums func() (int64, error)
	db      *database
}

func newNotificationsPaginationAdapter(config *notificationsRequestConfig, db *database) *notificationsPaginationAdapter {
	p := &notificationsPaginationAdapter{config: config, db: db}
	p.getNums = sync.OnceValues(func() (int64, error) {
		nums, err := p.db.countNotifications(p.config)
		return int64(nums), err
	})
	return p
}

func (p *notificationsPaginationAdapter) Nums() (int64, error) {
	return p.getNums()
}

func (p *notificationsPaginationAdapter) Slice(offset, length int, data any) error {
	modifiedConfig := *p.config
	modifiedConfig.offset = offset
	modifiedConfig.limit = length

	notifications, err := p.db.getNotifications(&modifiedConfig)
	reflect.ValueOf(data).Elem().Set(reflect.ValueOf(&notifications).Elem())
	return err
}

func (a *goBlog) notificationsAdmin(w http.ResponseWriter, r *http.Request) {
	// Adapter
	p := paginator.New(newNotificationsPaginationAdapter(&notificationsRequestConfig{}, a.db), 10)
	var notifications []*notification
	nav, err := readPage(r, p, notificationsPath, &notifications)
	if err != nil {
		a.serveError(w, r, err.Error(), http.StatusInternalServerError)
		return
	}
	// Render
	a.render(w, r, a.renderNotificationsAdmin, &renderData{
		Data: &notificationsRenderData{
			notifications: notifications,
			pagination:    nav,
		},
	})
}

func (a *goBlog) notificationsAdminDelete(w http.ResponseWriter, r *http.Request) {
	if idString := r.FormValue("notificationid"); idString != "" { //nolint:gosec
		// Delete single notification with id
		id, err := strconv.Atoi(idString)
		if err != nil {
			a.serveError(w, r, err.Error(), http.StatusBadRequest)
			return
		}
		err = a.db.deleteNotification(id)
		if err != nil {
			a.serveError(w, r, err.Error(), http.StatusInternalServerError)
			return
		}
	} else {
		// Delete all notifications
		err := a.db.deleteAllNotifications()
		if err != nil {
			a.serveError(w, r, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	http.Redirect(w, r, ".", http.StatusFound)
}
