package office

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/secretbox"
)

// OfficeSettings are the admins' Office settings (office_settings). One
// stored value each; the migration writes the defaults.
type OfficeSettings struct {
	// Enabled: Office is on. Off, nothing opens in it and nothing
	// converts to PDF.
	Enabled bool `json:"enabled"`
	// HearthOffice is the engine's two addresses.
	HearthOffice EngineAddrs `json:"hearthOffice"`
	// WOPIURL is Hearth's address as the engine's server reaches it.
	WOPIURL string `json:"wopiUrl" maxLength:"500"`
	// WOPIAllow are the networks (CIDR, or one address) the engine's
	// requests may come from. Empty: any (the token and proof still apply).
	WOPIAllow []string `json:"wopiAllow" maxItems:"20"`
	// GroupIDs: only these groups' members may use Office. Empty: everyone.
	GroupIDs []int64 `json:"groupIds" maxItems:"200"`
	// Extensions that open in Office (lower case, no dot).
	Extensions []string `json:"extensions" maxItems:"100"`
	// DefaultFormat of new documents: ooxml or odf.
	DefaultFormat string    `json:"defaultFormat" enum:"ooxml,odf"`
	Watermark     Watermark `json:"watermark"`
	// PrimeEditor: Files lets Hearth Office's service worker fetch the
	// editor in the background (web/src/screens/office/prime.ts), so a
	// first open is as fast as a later one.
	PrimeEditor bool `json:"primeEditor"`
}

// EngineAddrs are the engine's two addresses.
type EngineAddrs struct {
	// URL is where browsers load the engine (https://office.example).
	URL string `json:"url" maxLength:"500"`
	// InternalURL is where Hearth's server reads its discovery
	// (http://hearth-office on a private network).
	InternalURL string `json:"internalUrl" maxLength:"500"`
}

// Watermark is secure view: when any condition holds, the editor shows the
// text across the document and offers no download, print or copying out.
type Watermark struct {
	Enabled bool `json:"enabled"`
	// Text, with {user}, {email} and {date} filled in.
	Text string `json:"text" maxLength:"200"`
	// All documents.
	All bool `json:"all,omitempty"`
	// ReadOnly: documents the person may only read.
	ReadOnly bool `json:"readOnly,omitempty"`
	// Shares: documents shared with the person (not their own).
	Shares bool `json:"shares,omitempty"`
	// Links: documents opened through a public link.
	Links bool `json:"links,omitempty"`
	// HideDownload: links with "hide download" set.
	HideDownload bool `json:"hideDownload,omitempty"`
	// GroupIDs: members of these groups.
	GroupIDs []int64 `json:"groupIds,omitempty" maxItems:"200"`
	// TagIDs: documents with one of these tags.
	TagIDs []int64 `json:"tagIds,omitempty" maxItems:"200"`
}

// ready says whether the engine can be used at all, and why not.
func (s OfficeSettings) ready() error {
	if !s.Enabled {
		return ErrOff
	}
	a := s.HearthOffice
	if a.URL == "" || a.InternalURL == "" || s.WOPIURL == "" {
		return ErrNotSetUp
	}
	return nil
}

func settingsOf(r store.OfficeSetting) OfficeSettings {
	return OfficeSettings{
		Enabled:      r.Enabled,
		HearthOffice: EngineAddrs{URL: r.HearthOfficeUrl, InternalURL: r.HearthOfficeInternalUrl},
		WOPIURL:      r.WopiUrl, WOPIAllow: r.WopiAllow, GroupIDs: r.GroupIds, Extensions: r.Extensions, DefaultFormat: r.DefaultFormat,
		Watermark: Watermark{Enabled: r.WatermarkEnabled, Text: r.WatermarkText, All: r.WatermarkAll, ReadOnly: r.WatermarkReadOnly,
			Shares: r.WatermarkShares, Links: r.WatermarkLinks, HideDownload: r.WatermarkHideDownload,
			GroupIDs: r.WatermarkGroupIds, TagIDs: r.WatermarkTagIds},
		PrimeEditor: r.PrimeEditor,
	}
}

// OfficeStatus is what the admin screen shows beside the settings: whether the
// engine answers, what it opens, and whether it signs its requests.
type OfficeStatus struct {
	Ready   bool   `json:"ready"`
	Message string `json:"message"`
	// Signed: the engine's discovery carries a proof key, so every request
	// it makes is checked against it.
	Signed bool `json:"signed"`
	// Edit and View are the extensions the engine edits, or only shows.
	Edit []string `json:"edit"`
	View []string `json:"view"`
	// AssistantPossible: a model proxy is set up (the AI Tools reach it
	// through Hearth; the engine's key is no longer needed for them).
	AssistantPossible bool `json:"assistantPossible"`
	// Assistant and AssistantModel: the editor's assistant as set in
	// Administration, Copilot (shared with the Copilot; read only here).
	Assistant      bool   `json:"assistant"`
	AssistantModel string `json:"assistantModel"`
}

// AdminView is the admin screen's data.
type AdminView struct {
	Settings OfficeSettings `json:"settings"`
	Status   OfficeStatus   `json:"status"`
	// Tags names the watermark's tags: an admin may have chosen one that
	// the admin asking has not made or seen on a file.
	Tags []WatermarkTag `json:"tags"`
}

// WatermarkTag is a tag the watermark is set for.
type WatermarkTag struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Admin reads the settings and checks the engine.
func (s *Service) Admin(ctx context.Context) (AdminView, error) {
	row, err := s.settingsRow(ctx)
	if err != nil {
		return AdminView{}, err
	}
	set := settingsOf(row)
	names, err := s.q.TagNames(ctx, row.WatermarkTagIds)
	if err != nil {
		return AdminView{}, err
	}
	tags := make([]WatermarkTag, len(names))
	for i, t := range names {
		tags[i] = WatermarkTag{ID: t.ID, Name: t.Name}
	}
	st := OfficeStatus{AssistantPossible: s.llm.url != "", Edit: []string{}, View: []string{}}
	if st.Assistant, st.AssistantModel, err = s.assistantOn(ctx); err != nil {
		return AdminView{}, err
	}
	if err := set.ready(); err != nil {
		var f *fault.Error
		errors.As(err, &f)
		st.Message = f.Message
		return AdminView{Settings: set, Status: st, Tags: tags}, nil
	}
	d, err := s.discovery(ctx, set)
	if err != nil {
		st.Message = "The engine's discovery could not be read: " + err.Error()
		return AdminView{Settings: set, Status: st, Tags: tags}, nil
	}
	st.Ready, st.Message, st.Signed = true, "Connected", d.proof.current != nil
	st.Edit, st.View = d.extensions()
	return AdminView{Settings: set, Status: st, Tags: tags}, nil
}

// cleanURL checks an address an admin typed: empty, or http(s) with a host
// and no query; the trailing slash goes.
func cleanURL(field, v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fault.Invalid("bad_url", field+" must be an http or https address")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// knownExtensions are what an admin may let open in Office: every format
// the engine opens.
var knownExtensions = []string{
	"docx", "docm", "dotx", "dotm", "doc", "dot", "odt", "ott", "rtf", "txt", "fodt",
	"xlsx", "xlsm", "xltx", "xltm", "xls", "xlt", "ods", "ots", "csv", "fods",
	"pptx", "pptm", "potx", "potm", "ppt", "pot", "ppsx", "pps", "odp", "otp", "fodp",
	"pdf", "vsdx",
}

// SetAdmin checks and stores the admins' settings.
func (s *Service) SetAdmin(ctx context.Context, in OfficeSettings) (AdminView, error) {
	var err error
	p := store.SetOfficeSettingsParams{Enabled: in.Enabled, DefaultFormat: in.DefaultFormat}
	if in.DefaultFormat != "ooxml" && in.DefaultFormat != "odf" {
		return AdminView{}, fault.Invalid("bad_format", "The default format is ooxml or odf")
	}
	for _, f := range []struct {
		name string
		in   string
		out  *string
	}{
		{"The Hearth Office address", in.HearthOffice.URL, &p.HearthOfficeUrl},
		{"Hearth Office's internal address", in.HearthOffice.InternalURL, &p.HearthOfficeInternalUrl},
		{"Hearth's address for the engine", in.WOPIURL, &p.WopiUrl},
	} {
		if *f.out, err = cleanURL(f.name, f.in); err != nil {
			return AdminView{}, err
		}
	}
	p.WopiAllow = []string{}
	for _, a := range in.WOPIAllow {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		if _, err := allowPrefix(a); err != nil {
			return AdminView{}, fault.Invalid("bad_allow", "The allow list takes networks such as 172.18.0.0/16 or single addresses")
		}
		p.WopiAllow = append(p.WopiAllow, a)
	}
	p.Extensions = []string{}
	for _, e := range in.Extensions {
		e = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(e), "."))
		if e == "" || slices.Contains(p.Extensions, e) {
			continue
		}
		if !slices.Contains(knownExtensions, e) {
			return AdminView{}, fault.Invalid("bad_extension", "Office does not open ."+e+" files")
		}
		p.Extensions = append(p.Extensions, e)
	}
	p.GroupIds = nonNil(in.GroupIDs)
	w := in.Watermark
	if w.Enabled && strings.TrimSpace(w.Text) == "" {
		return AdminView{}, fault.Invalid("bad_watermark", "A watermark needs its text")
	}
	p.WatermarkEnabled, p.WatermarkText, p.WatermarkAll, p.WatermarkReadOnly = w.Enabled, strings.TrimSpace(w.Text), w.All, w.ReadOnly
	p.WatermarkShares, p.WatermarkLinks, p.WatermarkHideDownload = w.Shares, w.Links, w.HideDownload
	p.WatermarkGroupIds, p.WatermarkTagIds = nonNil(w.GroupIDs), nonNil(w.TagIDs)
	p.PrimeEditor = in.PrimeEditor
	if _, err := s.q.SetOfficeSettings(ctx, p); err != nil {
		return AdminView{}, err
	}
	s.forget()
	return s.Admin(ctx)
}

func nonNil(v []int64) []int64 {
	if v == nil {
		return []int64{}
	}
	return v
}

// allowPrefix reads one allow-list entry: a CIDR or a single address.
func allowPrefix(a string) (netip.Prefix, error) {
	if p, err := netip.ParsePrefix(a); err == nil {
		return p.Masked(), nil
	}
	ip, err := netip.ParseAddr(a)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(ip, ip.BitLen()), nil
}

// AppOn and SetAppOn are Office's switch as Administration, Apps works it
// (appswitch.Switch): the same setting as Office's own page. Office is set
// up once its addresses are given.
func (s *Service) AppOn(ctx context.Context) (ready, on bool, err error) {
	set, err := s.current(ctx)
	if err != nil {
		return false, false, err
	}
	on = set.Enabled
	set.Enabled = true
	return set.ready() == nil, on, nil
}

// SetAppOn switches Office on or off and changes nothing else.
func (s *Service) SetAppOn(ctx context.Context, on bool) error {
	if err := s.q.SetOfficeEnabled(ctx, on); err != nil {
		return err
	}
	s.forget()
	return nil
}

// Configure switches Office on or off and sets the addresses alone, for
// `hearth office set` on a new deploy; the rest keeps its stored values.
func (s *Service) Configure(ctx context.Context, enabled bool, ho EngineAddrs, wopiURL string, allow []string) (AdminView, error) {
	row, err := s.settingsRow(ctx)
	if err != nil {
		return AdminView{}, err
	}
	set := settingsOf(row)
	set.Enabled, set.HearthOffice, set.WOPIURL, set.WOPIAllow = enabled, ho, wopiURL, allow
	return s.SetAdmin(ctx, set)
}

// OfficePersonal is a person's own Office settings as the screen shows them:
// secrets only as "set" or not, never their values.
type OfficePersonal struct {
	// Interface: tabbed (the ribbon) or compact.
	Interface string `json:"interface" enum:"tabbed,compact"`
	// Theme: hearth (as Hearth's own light or dark), light or dark.
	Theme string `json:"theme" enum:"hearth,light,dark"`
	// ZoteroSet: a Zotero key is stored (the editor's Zotero add-in gets
	// it).
	ZoteroSet bool `json:"zoteroSet"`
	// Signing is the person's own signing certificate, kept here for
	// Signing's PDFs (internal/signing).
	Signing *Cert `json:"signing,omitempty"`
}

// Cert describes a stored signing certificate.
type Cert struct {
	Subject  string    `json:"subject"`
	Issuer   string    `json:"issuer"`
	NotAfter time.Time `json:"notAfter"`
}

// OfficePersonalInput changes a person's settings. A nil secret keeps what is
// stored; an empty one removes it.
type OfficePersonalInput struct {
	Interface string  `json:"interface" enum:"tabbed,compact"`
	Theme     string  `json:"theme" enum:"hearth,light,dark"`
	ZoteroKey *string `json:"zoteroKey,omitempty" maxLength:"200"`
	// Signing: the certificate, its private key and the CA chain, PEM.
	// All three together, or all three empty to remove them.
	SignCert *string `json:"signCert,omitempty" maxLength:"20000"`
	SignKey  *string `json:"signKey,omitempty" maxLength:"20000"`
	SignCA   *string `json:"signCa,omitempty" maxLength:"60000"`
}

// personalRow is a person's row, or the defaults the table declares.
func (s *Service) personalRow(ctx context.Context, userID int64) (store.UserOffice, error) {
	row, err := s.q.GetUserOffice(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.UserOffice{UserID: userID, Interface: "tabbed", Theme: "hearth"}, nil
	}
	return row, err
}

// OfficePersonal reads a person's settings.
func (s *Service) OfficePersonal(ctx context.Context, userID int64) (OfficePersonal, error) {
	row, err := s.personalRow(ctx, userID)
	if err != nil {
		return OfficePersonal{}, err
	}
	out := OfficePersonal{Interface: row.Interface, Theme: row.Theme, ZoteroSet: len(row.ZoteroKey) > 0}
	if row.SignCert != "" {
		if c, err := parseCert(row.SignCert); err == nil {
			out.Signing = &Cert{Subject: c.Subject.String(), Issuer: c.Issuer.String(), NotAfter: c.NotAfter}
		}
	}
	return out, nil
}

// sealContext binds a sealed personal secret to its owner and purpose.
func sealContext(userID int64, what string) string {
	return "office:" + what + ":" + itoa(userID)
}

// SetPersonal checks and stores a person's settings.
func (s *Service) SetPersonal(ctx context.Context, userID int64, in OfficePersonalInput) (OfficePersonal, error) {
	row, err := s.personalRow(ctx, userID)
	if err != nil {
		return OfficePersonal{}, err
	}
	if in.Interface != "tabbed" && in.Interface != "compact" {
		return OfficePersonal{}, fault.Invalid("bad_interface", "The interface is tabbed or compact")
	}
	if in.Theme != "hearth" && in.Theme != "light" && in.Theme != "dark" {
		return OfficePersonal{}, fault.Invalid("bad_theme", "The theme is hearth, light or dark")
	}
	row.Interface, row.Theme = in.Interface, in.Theme
	if in.ZoteroKey != nil {
		row.ZoteroKey = nil
		if k := strings.TrimSpace(*in.ZoteroKey); k != "" {
			if row.ZoteroKey, err = s.box.Seal([]byte(k), sealContext(userID, "zotero")); err != nil {
				return OfficePersonal{}, err
			}
		}
	}
	if in.SignCert != nil || in.SignKey != nil || in.SignCA != nil {
		c, k, ca := deref(in.SignCert), deref(in.SignKey), deref(in.SignCA)
		switch {
		case c == "" && k == "" && ca == "":
			row.SignCert, row.SignCa, row.SignKey = "", "", nil
		case c == "" || k == "":
			return OfficePersonal{}, fault.Invalid("bad_certificate", "A signing certificate needs its private key")
		default:
			if _, err := parseCert(c); err != nil {
				return OfficePersonal{}, fault.Invalid("bad_certificate", "The certificate is not a PEM certificate")
			}
			if b, _ := pem.Decode([]byte(k)); b == nil || !strings.Contains(b.Type, "PRIVATE KEY") {
				return OfficePersonal{}, fault.Invalid("bad_certificate", "The private key is not a PEM private key")
			}
			if ca != "" {
				if _, err := parseCert(ca); err != nil {
					return OfficePersonal{}, fault.Invalid("bad_certificate", "The CA chain is not PEM certificates")
				}
			}
			row.SignCert, row.SignCa = c, ca
			if row.SignKey, err = s.box.Seal([]byte(k), sealContext(userID, "signkey")); err != nil {
				return OfficePersonal{}, err
			}
		}
	}
	if err := s.q.PutUserOffice(ctx, store.PutUserOfficeParams{UserID: userID, Interface: row.Interface, Theme: row.Theme,
		ZoteroKey: row.ZoteroKey, SignCert: row.SignCert, SignCa: row.SignCa, SignKey: row.SignKey}); err != nil {
		return OfficePersonal{}, err
	}
	return s.OfficePersonal(ctx, userID)
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

// parseCert reads the first PEM certificate.
func parseCert(p string) (*x509.Certificate, error) {
	b, _ := pem.Decode([]byte(p))
	if b == nil || b.Type != "CERTIFICATE" {
		return nil, errors.New("no certificate")
	}
	return x509.ParseCertificate(b.Bytes)
}

// zoteroKey is the person's own Zotero key, opened from its seal, for
// their own editor's Zotero add-in ("" when none is stored).
func (s *Service) zoteroKey(ctx context.Context, userID int64) string {
	row, err := s.personalRow(ctx, userID)
	if err != nil || len(row.ZoteroKey) == 0 {
		return ""
	}
	k, err := s.box.Open(row.ZoteroKey, sealContext(userID, "zotero"))
	if err != nil {
		return ""
	}
	return string(k)
}

// SigningMaterial is a person's own signing certificate, its private key
// and CA chain (PEM), as kept for Office. Signing (internal/signing) signs
// PDFs with the same material, so there is one store of it. An empty
// certificate: none stored.
func (s *Service) SigningMaterial(ctx context.Context, userID int64) (cert, key, chain string, err error) {
	row, err := s.personalRow(ctx, userID)
	if err != nil || row.SignCert == "" || len(row.SignKey) == 0 {
		return "", "", "", err
	}
	k, err := s.box.Open(row.SignKey, sealContext(userID, "signkey"))
	if err != nil {
		return "", "", "", err
	}
	return row.SignCert, string(k), row.SignCa, nil
}

// SetSigningMaterial stores a person's own signing certificate, key and
// chain (all empty: removes them), keeping their other Office settings.
func (s *Service) SetSigningMaterial(ctx context.Context, userID int64, cert, key, chain string) error {
	row, err := s.personalRow(ctx, userID)
	if err != nil {
		return err
	}
	_, err = s.SetPersonal(ctx, userID, OfficePersonalInput{Interface: row.Interface, Theme: row.Theme, SignCert: &cert, SignKey: &key, SignCA: &chain})
	return err
}

// SealedColumns are a person's Office secrets, sealed with the key Office
// derives from the master key (internal/reseal).
var SealedColumns = []secretbox.Column{
	{Table: "user_office", Column: "zotero_key", Fields: []string{"user_id"}, Key: secretsBox,
		Context: secretbox.ByID(func(id int64) string { return sealContext(id, "zotero") })},
	{Table: "user_office", Column: "sign_key", Fields: []string{"user_id"}, Key: secretsBox,
		Context: secretbox.ByID(func(id int64) string { return sealContext(id, "signkey") })},
}

// secretsBox is the Box Office seals personal secrets with: a key derived
// from the master key for this one purpose.
func secretsBox(masterKey []byte) (*secretbox.Box, error) {
	return secretbox.New(deriveKey(masterKey, "office-secrets"))
}
