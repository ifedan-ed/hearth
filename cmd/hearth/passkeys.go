package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"hearth/internal/config"
	"hearth/internal/nativeapp"
)

// passkeysCommand is `hearth passkeys check`: this Hearth asked at its own
// PUBLIC_URL as a phone asks it, through the reverse proxy and all, and what
// each finding means for signing in to the apps with a passkey. It only
// reads, and fails when passkeys cannot work in the apps at all.
func passkeysCommand(args []string) error {
	if len(args) != 1 || args[0] != "check" {
		return errors.New("usage: hearth passkeys check")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	client := &http.Client{Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	broken := false
	for _, f := range nativeapp.Check(ctx, client, cfg.PublicURL) {
		if f.OK {
			fmt.Println("ok     ", f.What)
			continue
		}
		mark := "note   "
		if f.Needed {
			mark, broken = "PROBLEM", true
		}
		fmt.Printf("%s %s: %s\n        Means: %s\n", mark, f.What, f.Problem, f.Means)
	}
	if broken {
		return errors.New("passkeys do not work in the apps on this server yet")
	}
	return nil
}
