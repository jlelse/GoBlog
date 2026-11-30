package main

import (
	"errors"
	"net/url"
	"strings"

	"github.com/nicholas-fedor/shoutrrr/pkg/services/chat/matrix"
)

func (cfg *configMatrix) enabled() bool {
	return cfg != nil && cfg.Enabled && cfg.HomeServer != "" && cfg.Username != "" && cfg.Password != "" && strings.TrimSpace(cfg.Room) != ""
}

func (cfg *configMatrix) notificationURL() (*url.URL, error) {
	if !cfg.enabled() {
		return nil, nil
	}
	rawURL := cfg.HomeServer
	if !strings.Contains(rawURL, "://") {
		rawURL = "https://" + strings.TrimPrefix(rawURL, "//")
	}
	homeserver, err := url.Parse(rawURL)
	if err != nil || !isHTTPURLParsed(homeserver) {
		return nil, errors.New("invalid Matrix homeserver URL")
	}
	if homeserver.Path != "" && homeserver.Path != "/" {
		return nil, errors.New("unsupported Matrix homeserver URL: use a client API server without a base path")
	}
	if strings.Contains(cfg.Room, ",") {
		return nil, errors.New("unsupported Matrix room alias containing a comma: use its room ID instead")
	}
	config := matrix.Config{
		Host:       homeserver.Host,
		User:       cfg.Username,
		Password:   cfg.Password,
		DisableTLS: homeserver.Scheme == "http",
		Rooms:      []string{cfg.Room},
	}
	return config.GetURL(), nil
}
