package main

import (
	"cmp"
	"errors"
	"net/url"
	"strings"

	"github.com/nicholas-fedor/shoutrrr/pkg/services/push/ntfy"
)

func (cfg *configNtfy) enabled() bool {
	return cfg != nil && cfg.Enabled && cfg.Topic != ""
}

func (cfg *configNtfy) notificationURL() (*url.URL, error) {
	if !cfg.enabled() {
		return nil, nil
	}
	server, err := url.Parse(cmp.Or(cfg.Server, "https://"+ntfy.DefaultHost))
	if err != nil || !isHTTPURLParsed(server) {
		return nil, errors.New("invalid ntfy server URL")
	}
	topicPath := strings.TrimPrefix(cfg.Topic, "ntfy.sh/")
	config := ntfy.Config{
		Host:       server.Host,
		Topic:      strings.TrimSuffix(server.Path, "/") + "/" + topicPath,
		DisableTLS: server.Scheme == "http",
		Cache:      true,
		Firebase:   true,
		Email:      cfg.Email,
		Username:   cfg.User,
		Password:   cfg.Pass,
	}
	return config.GetURL(), nil
}
