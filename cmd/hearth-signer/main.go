// Command hearth-signer is Hearth's profile signer (internal/signer): a
// small service in its own container that holds the key which signs the
// native apps' Contacts and Calendar configuration profiles, so Hearth
// never holds it. Hearth reaches it over an internal network with a
// shared secret (SIGNER_URL and SIGNER_SECRET_FILE in Hearth's settings).
//
//	hearth-signer              serve (settings below)
//	hearth-signer healthcheck  exit 0 when the local server answers
//
// Settings (docs/protocols.md, "Signing the contacts and calendars profile"):
//
//	SIGNER_LISTEN       where to serve (default :8090)
//	SIGNER_DOMAIN       Hearth's host name (required)
//	SIGNER_MAIL_HOST    Hearth Mail's host name: profiles' mail accounts
//	                    must point at it (unset: mail accounts are refused)
//	SIGNER_SECRET_FILE  the shared secret, 32 characters or more (required)
//	SIGNER_STATE_DIR    the admin's mode and an uploaded certificate (required)
//
// and at most one source of the domain's TLS certificate, read-only:
//
//	SIGNER_CERT_FILE + SIGNER_KEY_FILE  PEM files (certbot's fullchain.pem
//	                                    and privkey.pem, or any copy)
//	SIGNER_CADDY_DIR                    Caddy's data directory
//	SIGNER_TRAEFIK_ACME                 Traefik's acme.json
//
// With none, only an uploaded certificate can sign.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"hearth/internal/signer"
	"hearth/internal/signer/api"
)

// refreshEvery is how often the domain certificate's files are looked at
// (a stat each); a renewal is picked up within this.
const refreshEvery = time.Minute

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: hearth-signer [healthcheck]")
		os.Exit(2)
	}
	if err := run(log); err != nil {
		log.Error("hearth-signer", "err", err)
		os.Exit(1)
	}
}

// listen is SIGNER_LISTEN or its default.
func listen() string {
	if v := os.Getenv("SIGNER_LISTEN"); v != "" {
		return v
	}
	return ":8090"
}

// settings reads the environment; every mistake is named at once.
func settings() (signer.Config, []byte, error) {
	var errs []error
	need := func(k string) string {
		v := os.Getenv(k)
		if v == "" {
			errs = append(errs, fmt.Errorf("%s is required", k))
		}
		return v
	}
	cfg := signer.Config{Domain: strings.ToLower(need("SIGNER_DOMAIN")), StateDir: need("SIGNER_STATE_DIR"),
		MailHost: strings.ToLower(os.Getenv("SIGNER_MAIL_HOST"))}
	// A host name, not an address: a scheme, path or port here would never
	// match a profile's Host and every mail profile would be refused.
	if h := cfg.MailHost; h != "" && strings.ContainsAny(h, ":/@ ") {
		errs = append(errs, errors.New("SIGNER_MAIL_HOST is a host name only (mail.example.com), without scheme, port or path"))
	}
	var secret []byte
	if p := need("SIGNER_SECRET_FILE"); p != "" {
		b, err := os.ReadFile(p)
		secret = []byte(strings.TrimSpace(string(b)))
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("SIGNER_SECRET_FILE: %w", err))
		case len(secret) < 32:
			errs = append(errs, errors.New("SIGNER_SECRET_FILE: the secret is shorter than 32 characters"))
		}
	}
	var sources []signer.Source
	cert, key := os.Getenv("SIGNER_CERT_FILE"), os.Getenv("SIGNER_KEY_FILE")
	switch {
	case cert != "" && key != "":
		sources = append(sources, signer.Files{Cert: cert, Key: key})
	case cert != "" || key != "":
		errs = append(errs, errors.New("SIGNER_CERT_FILE and SIGNER_KEY_FILE go together"))
	}
	if d := os.Getenv("SIGNER_CADDY_DIR"); d != "" {
		sources = append(sources, signer.Caddy{Dir: d, Domain: cfg.Domain})
	}
	if f := os.Getenv("SIGNER_TRAEFIK_ACME"); f != "" {
		sources = append(sources, signer.Traefik{File: f, Domain: cfg.Domain})
	}
	switch len(sources) {
	case 0:
	case 1:
		cfg.Source = sources[0]
	default:
		errs = append(errs, errors.New("set one certificate source: SIGNER_CERT_FILE and SIGNER_KEY_FILE, SIGNER_CADDY_DIR or SIGNER_TRAEFIK_ACME"))
	}
	return cfg, secret, errors.Join(errs...)
}

func run(log *slog.Logger) error {
	cfg, secret, err := settings()
	if err != nil {
		return err
	}
	cfg.Log = log
	s, err := signer.New(cfg)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	// SIGHUP reads the certificate's files at once (after a renewal by
	// hand, say); the timer does it within refreshEvery anyway.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		t := time.NewTicker(refreshEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			case <-hup:
			}
			s.Refresh()
		}
	}()
	srv := &http.Server{
		Addr:              listen(),
		Handler:           signer.Handler(s, secret, log),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	st := s.Status()
	log.Info("hearth-signer serving", "listen", srv.Addr, "domain", cfg.Domain, "mail_host", cfg.MailHost, "mode", string(st.Mode),
		"active", string(st.Active), "domain_problem", st.Domain.Problem)
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(sctx)
	}
}

// healthcheck asks the local server's health path (the image has no
// shell or curl for Docker's check).
func healthcheck() int {
	addr := listen()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 1
	}
	if host == "" {
		host = "127.0.0.1"
	}
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + net.JoinHostPort(host, port) + api.PathHealth)
	if err != nil {
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
