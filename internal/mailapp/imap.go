package mailapp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/imapjmap"
	"hearth/internal/jmap"
	"hearth/internal/jobs"
)

// IMAP and SMTP accounts through the connector (internal/imapjmap), which
// answers JMAP itself, so the rest of the mail app treats them as any
// other account.

// dbBlobs keeps the connector's uploaded blobs in Postgres (mail_blobs):
// every instance sees them, and unlike Valkey (sessions, live events) a
// few large attachments cannot crowd anything out.
type dbBlobs struct{ q *store.Queries }

func (b dbBlobs) Put(ctx context.Context, key string, data []byte, ttl time.Duration) error {
	return b.q.PutMailBlob(ctx, store.PutMailBlobParams{Key: key, Data: data, ExpiresAt: time.Now().Add(ttl)})
}

func (b dbBlobs) Get(ctx context.Context, key string) ([]byte, error) {
	data, err := b.q.MailBlob(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, imapjmap.ErrBlobNotFound
	}
	return data, err
}

func security(s string) imapjmap.Security {
	switch s {
	case "starttls":
		return imapjmap.StartTLS
	case "none":
		return imapjmap.None
	}
	return imapjmap.TLS
}

// UseIMAP wires the connector in, and the hourly clean-up of its blobs.
func (s *Service) UseIMAP() {
	blobs := dbBlobs{q: store.New(s.pool)}
	s.imap = func(ctx context.Context, a MailAccount, im IMAPSettings, sec Secret, xo XOAuth2) (jmap.Conn, error) {
		smtpUser := im.SMTPUsername
		if smtpUser == "" {
			smtpUser = im.Username
		}
		auth := func(user string) imapjmap.Auth {
			if xo != nil {
				return imapjmap.Auth{Username: user, Token: imapjmap.TokenFunc(xo)}
			}
			return imapjmap.Auth{Username: user, Password: sec.Password}
		}
		cfg := imapjmap.Config{
			Name:         im.Email,
			IMAP:         imapjmap.Server{Host: im.Host, Port: im.Port, Security: security(im.Security), Auth: auth(im.Username)},
			SMTP:         imapjmap.Server{Host: im.SMTPHost, Port: im.SMTPPort, Security: security(im.SMTPSecurity), Auth: auth(smtpUser)},
			Identities:   []imapjmap.Identity{{Name: im.Name, Email: im.Email}},
			SentByServer: im.FilesSent,
			AllowPrivate: s.cfg.AllowPrivate,
			PrivateHosts: s.cfg.PrivateServers,
			TLS:          s.imapTLS,
		}
		if strings.TrimSpace(im.SieveHost) != "" {
			port := im.SievePort
			if port == 0 {
				port = 4190
			}
			// ManageSieve upgrades with STARTTLS (RFC 5804); plain only on a
			// test machine.
			sv := imapjmap.StartTLS
			if s.cfg.AllowPrivate && im.Security == "none" {
				sv = imapjmap.None
			}
			cfg.Sieve = imapjmap.Server{Host: im.SieveHost, Port: port, Security: sv, Auth: auth(im.Username)}
		}
		return imapjmap.New(cfg, blobs)
	}
	s.jobs.Register(jobs.Kind{Name: "mail.blobs_expiry", Every: time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		_, err := store.New(s.pool).PurgeMailBlobs(ctx)
		return err
	}})
}
