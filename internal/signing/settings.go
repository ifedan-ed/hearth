package signing

// The admins' signing settings (signing_settings, one row): the
// disclosure signers agree to before signing electronically, whether
// completed documents get archive timestamps, how long Hearth keeps its
// records, and a remote signing service (a QTSP, through the Cloud
// Signature Consortium API) with a check of what it offers.

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/signing/csc"
)

// SigningSettings are the values an admin sets.
type SigningSettings struct {
	// Disclosure is what a signer reads and agrees to before signing.
	Disclosure string `json:"disclosure" minLength:"1" maxLength:"8000"`
	// Archive: all (every completed document and record gets an archive
	// timestamp, renewed before it ages) or none.
	Archive string `json:"archive" enum:"all,none"`
	// Keep*Days: how long Hearth keeps its own record (0: for ever).
	KeepCompletedDays int `json:"keepCompletedDays" minimum:"0" maximum:"36500"`
	KeepClosedDays    int `json:"keepClosedDays" minimum:"0" maximum:"36500"`
	KeepEvidenceDays  int `json:"keepEvidenceDays" minimum:"0" maximum:"36500"`
	// QTSPURL is a remote signing service's CSC API address ("" none).
	QTSPURL      string `json:"qtspUrl" maxLength:"500"`
	QTSPClientID string `json:"qtspClientId" maxLength:"200"`
	// MailWording is the admins' subject and heading per signing mail
	// (mailtpl.go); a mail left out, or an empty value, is Hearth's own.
	MailWording map[MailKind]Wording `json:"mailWording,omitempty" required:"false"`
}

// SigningSettingsView is the settings with what the admin screen also needs.
type SigningSettingsView struct {
	Settings SigningSettings `json:"settings"`
	// QTSPSecretSet: a client secret is stored (it is never sent back).
	QTSPSecretSet bool `json:"qtspSecretSet"`
	// Timestamps: a timestamp authority is set up (archive timestamps
	// need one).
	Timestamps bool      `json:"timestamps"`
	Mail       bool      `json:"mail"`
	UpdatedAt  time.Time `json:"updatedAt"`
	// Mails are the signing mails with Hearth's own wording beside the
	// admins', and Placeholders the names the wording may use.
	Mails        []MailText `json:"mails"`
	Placeholders []string   `json:"placeholders"`
}

// SigningSettingsInput is a change: the settings, and the client secret when it
// changes (nil keeps the stored one, "" removes it).
type SigningSettingsInput struct {
	Settings   SigningSettings `json:"settings"`
	QTSPSecret *string         `json:"qtspSecret,omitempty" maxLength:"500"`
}

func toSettings(r store.SigningSetting) SigningSettings {
	return SigningSettings{Disclosure: r.Disclosure, Archive: r.Archive, KeepCompletedDays: int(r.KeepCompletedDays),
		KeepClosedDays: int(r.KeepClosedDays), KeepEvidenceDays: int(r.KeepEvidenceDays), QTSPURL: r.QtspUrl, QTSPClientID: r.QtspClientID,
		MailWording: wordingOf(r.MailWording)}
}

// AdminSettings is the settings as the admin screen shows them.
func (s *Service) AdminSettings(ctx context.Context) (SigningSettingsView, error) {
	r, err := s.settings(ctx)
	if err != nil {
		return SigningSettingsView{}, err
	}
	v := SigningSettingsView{Settings: toSettings(r), QTSPSecretSet: len(r.QtspSecretSealed) > 0, Timestamps: s.d.Engine.TSA() != "",
		Mail: s.mailOn(), UpdatedAt: r.UpdatedAt, Placeholders: PlaceholderNames()}
	for _, d := range mailDefaults {
		v.Mails = append(v.Mails, MailText{Kind: d.kind, Label: d.label, Wording: v.Settings.MailWording[d.kind], Default: d.w})
	}
	return v, nil
}

// SetAdminSettings changes the settings.
func (s *Service) SetAdminSettings(ctx context.Context, in SigningSettingsInput) (SigningSettingsView, error) {
	cur, err := s.settings(ctx)
	if err != nil {
		return SigningSettingsView{}, err
	}
	v := in.Settings
	v.Disclosure = strings.TrimSpace(strings.ReplaceAll(v.Disclosure, "\r\n", "\n"))
	v.QTSPURL = strings.TrimSpace(v.QTSPURL)
	if v.Disclosure == "" {
		return SigningSettingsView{}, fault.Invalid("bad_disclosure", "The disclosure cannot be empty")
	}
	if v.QTSPURL != "" {
		if u, err := url.Parse(v.QTSPURL); err != nil || u.Scheme != "https" || u.Host == "" {
			return SigningSettingsView{}, fault.Invalid("bad_qtsp", "The signing service's address must start with https://")
		}
	}
	wording, err := cleanWording(v.MailWording)
	if err != nil {
		return SigningSettingsView{}, err
	}
	sealed := cur.QtspSecretSealed
	if in.QTSPSecret != nil {
		sealed = []byte{}
		if *in.QTSPSecret != "" {
			if sealed, err = s.box.Seal([]byte(*in.QTSPSecret), "signing:qtsp"); err != nil {
				return SigningSettingsView{}, err
			}
		}
	}
	if _, err := s.q.SetSigningSettings(ctx, store.SetSigningSettingsParams{Disclosure: v.Disclosure, Archive: v.Archive,
		KeepCompletedDays: int32(v.KeepCompletedDays), KeepClosedDays: int32(v.KeepClosedDays), KeepEvidenceDays: int32(v.KeepEvidenceDays),
		QtspUrl: v.QTSPURL, QtspClientID: strings.TrimSpace(v.QTSPClientID), QtspSecretSealed: sealed, MailWording: wording}); err != nil {
		return SigningSettingsView{}, err
	}
	return s.AdminSettings(ctx)
}

// QTSPCheck is what the remote signing service offers Hearth.
type QTSPCheck struct {
	Name        string           `json:"name"`
	Specs       string           `json:"specs"`
	Region      string           `json:"region,omitempty"`
	Credentials []csc.Credential `json:"credentials"`
}

// SetQTSPClient replaces the HTTP client the remote signing service is
// reached with (tests trust their own server's certificate).
func (s *Service) SetQTSPClient(c *http.Client) { s.qtspHTTP = c }

// CheckQTSP reaches the configured service: its description, signing in
// as Hearth, and its credentials.
func (s *Service) CheckQTSP(ctx context.Context) (QTSPCheck, error) {
	r, err := s.settings(ctx)
	if err != nil {
		return QTSPCheck{}, err
	}
	if r.QtspUrl == "" {
		return QTSPCheck{}, fault.Invalid("no_qtsp", "No signing service is set up")
	}
	secret := []byte{}
	if len(r.QtspSecretSealed) > 0 {
		if secret, err = s.box.Open(r.QtspSecretSealed, "signing:qtsp"); err != nil {
			return QTSPCheck{}, err
		}
	}
	c := &csc.Client{Base: r.QtspUrl, ClientID: r.QtspClientID, ClientSecret: string(secret), HTTP: s.qtspHTTP}
	bad := func(err error) error { return fault.New(502, "qtsp", err.Error()) }
	info, err := c.Info(ctx)
	if err != nil {
		return QTSPCheck{}, bad(err)
	}
	tok, err := c.Token(ctx, info)
	if err != nil {
		return QTSPCheck{}, bad(err)
	}
	creds, err := c.Credentials(ctx, tok)
	if err != nil {
		return QTSPCheck{}, bad(err)
	}
	return QTSPCheck{Name: info.Name, Specs: info.Specs, Region: info.Region, Credentials: creds}, nil
}

// mailOn reports whether mail can be sent.
func (s *Service) mailOn() bool { return s.d.Mailer != nil && s.d.Mailer.Enabled() }

// disclosure is the text signers agree to now, stored under its hash so
// the record keeps what each agreed to after the setting changes.
func (s *Service) disclosure(ctx context.Context) (text, sum string, err error) {
	r, err := s.settings(ctx)
	if err != nil {
		return "", "", err
	}
	sum = sha256Hex([]byte(r.Disclosure))
	return r.Disclosure, sum, s.q.AddDisclosure(ctx, store.AddDisclosureParams{Sha256: sum, Text: r.Disclosure})
}

// CodesOn reports whether signers can be sent email codes.
func (s *Service) CodesOn() bool { return s.mailOn() }

// settings reads the settings row, making it with its defaults when it is
// missing (a database emptied by hand or by the tests).
func (s *Service) settings(ctx context.Context) (store.SigningSetting, error) {
	if err := s.q.EnsureSigningSettings(ctx); err != nil {
		return store.SigningSetting{}, err
	}
	return s.q.GetSigningSettings(ctx)
}
