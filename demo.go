package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func (a *goBlog) seedDemo(dir string) error {
	if a.cfg.Db.File != "file::memory:?cache=shared" || a.cfg.Db.DumpFile != "" || a.db != nil {
		return errors.New("demo requires a fresh shared in-memory database without dumps")
	}
	a.cfg.Server.listenHost = "127.0.0.1"
	if err := a.initDatabase(false); err != nil {
		return err
	}
	seed, err := os.ReadFile(filepath.Join(dir, "seed.sql"))
	if err != nil {
		return err
	}
	var tracks []any
	for _, file := range []string{"river.gpx", "meadow.gpx"} {
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			return err
		}
		tracks = append(tracks, string(data))
	}
	if err := a.db.execTransaction(context.Background(), string(seed), tracks...); err != nil {
		return err
	}
	password, err := generateInitialPassword()
	if err != nil {
		return err
	}
	if err := a.setPassword(password); err != nil {
		return err
	}
	if info, err := os.Stdout.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		fmt.Printf("Demo: %s\nLogin: %s / %s\n", a.cfg.Server.PublicAddress, a.cfg.User.Nick, password)
	}
	return nil
}
