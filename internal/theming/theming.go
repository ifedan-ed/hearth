// Package theming is Hearth's theming, as Nextcloud's theming app: the
// instance's name, slogan, primary colour, background, imprint and privacy
// links and its images (logo, header logo, favicon, background), set by
// admins; and each person's own theme (light, dark, high contrast, the
// dyslexia font), their Home layout and, when admins allow it, their own
// colour. The background (a colour or a picture) is the signed-out pages'
// only: the signed-in pages stand on neutral surfaces, and nobody has a
// background of their own (Maintainer, 2026-11-25: "follow Google").
//
// Everything the web app shows comes from Effective: the instance's
// settings with the person's on top. The web app's built-in stylesheet
// holds the default theme; CSS gives only what differs, so a default
// instance sends nothing extra. The Nextcloud clients read the same values
// from the capabilities (internal/ncapi).
package theming

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/svgsafe"
)

// The defaults, as the migration writes them (00016_theming.sql) and the
// web app's stylesheet draws them (web/src/styles.css).
const (
	DefaultName    = "Hearth"
	DefaultPrimary = "#0082c9"
)

// Image kinds an admin may upload.
var ImageKinds = []string{"logo", "logoheader", "favicon", "background"}

// MaxImage is the largest image accepted (a background photo; logos are
// far smaller).
const MaxImage = 5 << 20

// Themes a person may choose.
var Themes = []string{"system", "light", "dark", "light-contrast", "dark-contrast"}

// RetiredAppMenu is the "appMenu" setting that is gone (2026-11-25: the
// header has one arrangement, the launcher behind the nine dots, so
// there is nothing left to choose). A page loaded before the change, or
// an older client, still sends the field with a save: it is taken and
// dropped, so that save does not fail on a property the API no longer
// knows. It is never stored and never sent back.
type RetiredAppMenu struct {
	AppMenu string `json:"appMenu,omitempty" writeOnly:"true" deprecated:"true" maxLength:"16" doc:"Retired: accepted and ignored"`
}

// RetiredBackground is a person's own background that is gone
// (2026-11-26, migration 00068), taken and dropped for the same reason
// as RetiredAppMenu: Appearance pages loaded before the change send
// "background" and "hasImage" back with every save.
type RetiredBackground struct {
	Background string `json:"background,omitempty" writeOnly:"true" deprecated:"true" maxLength:"8" doc:"Retired: accepted and ignored"`
	HasImage   bool   `json:"hasImage,omitempty" writeOnly:"true" deprecated:"true" doc:"Retired: accepted and ignored"`
}

// The Home layouts (migration 00068; web/src/home/<layout>): Files first
// (the default), Overview and Today. HomeInstance is a person's "as the
// admins set it".
const (
	HomeFiles    = "files"
	HomeOverview = "overview"
	HomeToday    = "today"
	HomeInstance = "instance"
)

// ValidHome reports whether s names a Home layout.
func ValidHome(s string) bool { return s == HomeFiles || s == HomeOverview || s == HomeToday }

// Apps is an order for the apps and which of them are hidden (Appearance,
// "Apps"; the admins' default in Theming). The header's row and the app
// menu follow it; a hidden app still opens by its address and from
// search. The ids are the web app's module ids (web/src/modules): the
// server keeps the lists and does not know the apps, so an app added
// later needs nothing here. An app a list does not name takes its place
// beside its neighbour in the web app's registry.
type Apps struct {
	Order  []string `json:"order" maxItems:"64" doc:"App ids, first to last"`
	Hidden []string `json:"hidden" maxItems:"64" doc:"App ids left out of the header and the app menu"`
}

// PersonalApps is a person's own Apps: Custom false follows the
// instance's (and Order and Hidden are then empty).
type PersonalApps struct {
	Custom bool `json:"custom"`
	Apps
}

// DefaultAppOrder is Hearth's order, as the migration writes it
// (00031_app_order.sql) and the web app's registrations number it: the
// everyday apps first, so the header's row holds them.
var DefaultAppOrder = []string{"home", "mail", "calendar", "contacts", "tasks", "files", "notes", "teams", "spaces", "pdf", "passwords"}

// appID is a module id as the web app writes them.
var appID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// clean checks an Apps as sent: ids well formed, none twice in a list,
// at most 64 each. Nil lists become empty ones.
func (a Apps) clean() (Apps, error) {
	out := Apps{Order: []string{}, Hidden: []string{}}
	for i, list := range [][]string{a.Order, a.Hidden} {
		if len(list) > 64 {
			return Apps{}, errApps
		}
		seen := map[string]bool{}
		for _, id := range list {
			if !appID.MatchString(id) || seen[id] {
				return Apps{}, errApps
			}
			seen[id] = true
		}
		if i == 0 {
			out.Order = append(out.Order, list...)
		} else {
			out.Hidden = append(out.Hidden, list...)
		}
	}
	return out, nil
}

// Instance is the admins' theming.
type Instance struct {
	Name            string `json:"name" minLength:"1" maxLength:"64"`
	Slogan          string `json:"slogan" maxLength:"120"`
	Primary         string `json:"primary" pattern:"^#[0-9a-f]{6}$" doc:"#rrggbb"`
	BackgroundKind  string `json:"backgroundKind" enum:"default,color,image" doc:"default: the sign-in design's own (its collage, quiet page or daily photo)"`
	BackgroundColor string `json:"backgroundColor" pattern:"^#[0-9a-f]{6}$"`
	ImprintURL      string `json:"imprintUrl" maxLength:"500"`
	PrivacyURL      string `json:"privacyUrl" maxLength:"500"`
	// UserTheming lets people choose their own colour.
	UserTheming bool `json:"userTheming"`
	RetiredAppMenu
	// Apps is the default order of the apps and the ones hidden by
	// default.
	Apps Apps `json:"apps"`
	// HomeLayout is the Home people get unless they choose their own.
	HomeLayout string `json:"homeLayout,omitempty" enum:"files,overview,today" doc:"files: Upload, recent files and the day; overview: the account's figures and tables; today: the day's events, tasks and mail. Left out: unchanged (a page loaded before the setting existed)"`
	// SigninDesign is the design the signed-out pages are drawn in.
	SigninDesign string `json:"signinDesign,omitempty" enum:"split,card,photo" doc:"split: the form beside a collage of Hearth's own screens; card: a card on a quiet page; photo: a card on a full-page landscape. Left out: unchanged (a page loaded before the setting existed)"`
	// Images: kind to version, for the images that are set (read only).
	Images map[string]string `json:"images" readOnly:"true"`
}

// Personal is one person's theming.
type Personal struct {
	Theme        string `json:"theme" enum:"system,light,dark,light-contrast,dark-contrast"`
	DyslexiaFont bool   `json:"dyslexiaFont"`
	// Primary is "instance" or their own #rrggbb.
	Primary string `json:"primary" maxLength:"8" doc:"instance, or #rrggbb"`
	RetiredAppMenu
	RetiredBackground
	// Apps is their own order of the apps, when they made one.
	Apps PersonalApps `json:"apps"`
	// HomeLayout is "instance" (the admins' default) or their own choice.
	HomeLayout string `json:"homeLayout,omitempty" enum:"instance,files,overview,today" doc:"Left out: unchanged (a page loaded before the setting existed)"`
}

// Background is the signed-out pages' background: Hearth's own drawing
// (made from the primary colour by the web app's stylesheet), a colour,
// or an image over a colour. Always the instance's.
type Background struct {
	Kind  string `json:"kind" enum:"default,color,image"`
	Color string `json:"color"`
	URL   string `json:"url,omitempty"`
}

// Effective is the theming a person sees, ready to draw: the web app's
// Boot carries it and the theme stylesheet is made from it.
type Effective struct {
	Name          string     `json:"name"`
	Slogan        string     `json:"slogan"`
	Primary       string     `json:"primary"`
	Background    Background `json:"background"`
	LogoURL       string     `json:"logoUrl,omitempty"`
	LogoHeaderURL string     `json:"logoHeaderUrl,omitempty"`
	FaviconURL    string     `json:"faviconUrl,omitempty"`
	ImprintURL    string     `json:"imprintUrl,omitempty"`
	PrivacyURL    string     `json:"privacyUrl,omitempty"`
	Theme         string     `json:"theme"`
	DyslexiaFont  bool       `json:"dyslexiaFont"`
	// UserTheming: people may choose their own colour.
	UserTheming bool `json:"userTheming"`
	// Apps is the order of the apps for this person and the ones hidden:
	// their own when they made one, else the admins'.
	Apps Apps `json:"apps"`
	// HomeLayout is the Home this person gets: their own choice, else the
	// admins'.
	HomeLayout string `json:"homeLayout" enum:"files,overview,today"`
	// StylesheetURL is the theme stylesheet, "" when the defaults apply.
	StylesheetURL string `json:"stylesheetUrl,omitempty"`
	// SigninDesign is the design of the signed-out pages (the instance's;
	// a person has none of their own).
	SigninDesign string `json:"signinDesign" enum:"split,card,photo"`
}

// Service reads and changes theming.
type Service struct {
	q *store.Queries
}

// New builds the service on the database.
func New(pool *pgxpool.Pool) *Service {
	return &Service{q: store.New(pool)}
}

// ImagePath is where an instance image is served; v changes with it, so
// it is cached for good.
func ImagePath(kind, v string) string { return "/api/v1/theming/images/" + kind + "?v=" + v }

// Instance is the admins' theming with the images that are set.
func (s *Service) Instance(ctx context.Context) (Instance, error) {
	row, err := s.q.GetTheming(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		// The migration writes the row; put it back if it went.
		if err := s.q.EnsureTheming(ctx); err != nil {
			return Instance{}, err
		}
		row, err = s.q.GetTheming(ctx)
	}
	if err != nil {
		return Instance{}, err
	}
	tags, err := s.q.ListThemingImageTags(ctx)
	if err != nil {
		return Instance{}, err
	}
	in := Instance{Name: row.Name, Slogan: row.Slogan, Primary: row.PrimaryColor, BackgroundKind: row.BackgroundKind,
		BackgroundColor: row.BackgroundColor, ImprintURL: row.ImprintUrl, PrivacyURL: row.PrivacyUrl, UserTheming: row.UserTheming,
		Apps: Apps{Order: row.AppOrder, Hidden: row.AppHidden}, HomeLayout: row.HomeLayout, SigninDesign: row.SigninDesign, Images: map[string]string{}}
	for _, t := range tags {
		in.Images[t.Kind] = t.Etag
	}
	return in, nil
}

var (
	errColor      = fault.New(422, "bad_color", "Colours are #rrggbb")
	errURL        = fault.New(422, "bad_url", "Links start with https:// or http://")
	errName       = fault.New(422, "bad_name", "The name needs 1 to 64 characters")
	errNoImage    = fault.New(422, "no_background_image", "Upload a background image first")
	errBackground = fault.New(422, "bad_background", "The background is Hearth's, a colour or an image")
	errApps       = fault.New(422, "bad_apps", "The apps are a list of app ids, each once")
	errHome       = fault.New(422, "bad_home_layout", "The Home layout is files, overview or today")
	errDesign     = fault.New(422, "bad_signin_design", "The sign-in design is split, card or photo")
)

// SetInstance saves the admins' theming.
func (s *Service) SetInstance(ctx context.Context, in Instance) (Instance, error) {
	in.Name = strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(in.Name); n < 1 || n > 64 {
		return Instance{}, errName
	}
	in.Primary, in.BackgroundColor = strings.ToLower(in.Primary), strings.ToLower(in.BackgroundColor)
	if !ValidColor(in.Primary) || !ValidColor(in.BackgroundColor) {
		return Instance{}, errColor
	}
	for _, u := range []string{in.ImprintURL, in.PrivacyURL} {
		if !validLink(u) {
			return Instance{}, errURL
		}
	}
	if in.BackgroundKind != "default" && in.BackgroundKind != "color" && in.BackgroundKind != "image" {
		return Instance{}, errBackground
	}
	if in.HomeLayout == "" || in.SigninDesign == "" {
		// A page loaded before these settings existed does not send them.
		cur, err := s.Instance(ctx)
		if err != nil {
			return Instance{}, err
		}
		if in.HomeLayout == "" {
			in.HomeLayout = cur.HomeLayout
		}
		if in.SigninDesign == "" {
			in.SigninDesign = cur.SigninDesign
		}
	}
	if !ValidHome(in.HomeLayout) {
		return Instance{}, errHome
	}
	if !validDesign(in.SigninDesign) {
		return Instance{}, errDesign
	}
	apps, err := in.Apps.clean()
	if err != nil {
		return Instance{}, err
	}
	if in.BackgroundKind == "image" {
		if _, err := s.q.GetThemingImage(ctx, "background"); errors.Is(err, pgx.ErrNoRows) {
			return Instance{}, errNoImage
		}
	}
	if _, err := s.q.UpdateTheming(ctx, store.UpdateThemingParams{Name: in.Name, Slogan: strings.TrimSpace(in.Slogan),
		PrimaryColor: in.Primary, BackgroundKind: in.BackgroundKind, BackgroundColor: in.BackgroundColor,
		ImprintUrl: in.ImprintURL, PrivacyUrl: in.PrivacyURL, UserTheming: in.UserTheming,
		AppOrder: apps.Order, AppHidden: apps.Hidden, HomeLayout: in.HomeLayout, SigninDesign: in.SigninDesign}); err != nil {
		return Instance{}, err
	}
	return s.Instance(ctx)
}

// The sign-in designs (web/src/screens/signin): the migration's CHECK
// (00069) and the web app's Design type name the same three.
const (
	SigninSplit = "split"
	SigninCard  = "card"
	SigninPhoto = "photo"
)

func validDesign(d string) bool {
	return d == SigninSplit || d == SigninCard || d == SigninPhoto
}

// validLink is "" or an http(s) URL.
func validLink(s string) bool {
	if s == "" {
		return true
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

var (
	errKind  = fault.New(404, "no_such_image", "No such image")
	errImage = fault.New(422, "bad_image", "Images are PNG, JPEG, WebP, GIF or SVG, up to 5 MB")
)

// imageMime is the type of an accepted image, judged from its bytes (the
// browser's word is not taken).
func imageMime(data []byte) (string, bool) {
	if len(data) == 0 || len(data) > MaxImage {
		return "", false
	}
	switch m := http.DetectContentType(data); m {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "image/x-icon", "image/vnd.microsoft.icon":
		return m, true
	}
	// SVG is text to the sniffer; PutImage stores it sanitised.
	if svgsafe.Is(data) {
		return "image/svg+xml", true
	}
	return "", false
}

func version(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:8])
}

func validKind(kind string) bool {
	for _, k := range ImageKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// PutImage sets an instance image.
func (s *Service) PutImage(ctx context.Context, kind string, data []byte) error {
	if !validKind(kind) {
		return errKind
	}
	m, ok := imageMime(data)
	if !ok {
		return errImage
	}
	if m == "image/svg+xml" {
		// An SVG is kept only in its sanitised form (internal/svgsafe):
		// no script, no handler, nothing fetched from elsewhere. It is
		// still served with the sandboxing policy (httpapi), as a second
		// wall.
		clean, _, err := svgsafe.Clean(data)
		if err != nil {
			return errImage
		}
		data = clean
	}
	return s.q.PutThemingImage(ctx, store.PutThemingImageParams{Kind: kind, Mime: m, Data: data, Etag: version(data)})
}

// DeleteImage removes an instance image. Removing the background image
// while it is in use returns the background to its colour.
func (s *Service) DeleteImage(ctx context.Context, kind string) error {
	if !validKind(kind) {
		return errKind
	}
	if kind == "background" {
		in, err := s.Instance(ctx)
		if err != nil {
			return err
		}
		if in.BackgroundKind == "image" {
			in.BackgroundKind = "color"
			if _, err := s.SetInstance(ctx, in); err != nil {
				return err
			}
		}
	}
	return s.q.DeleteThemingImage(ctx, kind)
}

// Image is an instance image for serving.
func (s *Service) Image(ctx context.Context, kind string) (mime string, data []byte, etag string, err error) {
	if !validKind(kind) {
		return "", nil, "", errKind
	}
	row, err := s.q.GetThemingImage(ctx, kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, "", fault.NotFound
	}
	return row.Mime, row.Data, row.Etag, err
}

// Personal is a person's theming; the defaults when they never chose.
func (s *Service) Personal(ctx context.Context, userID int64) (Personal, error) {
	row, err := s.q.GetUserTheming(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Personal{Theme: "system", Primary: "instance", HomeLayout: HomeInstance,
			Apps: PersonalApps{Apps: Apps{Order: []string{}, Hidden: []string{}}}}, nil
	}
	if err != nil {
		return Personal{}, err
	}
	return Personal{Theme: row.Theme, DyslexiaFont: row.DyslexiaFont, Primary: row.PrimaryColor,
		Apps: PersonalApps{Custom: row.AppCustom, Apps: Apps{Order: row.AppOrder, Hidden: row.AppHidden}},
		HomeLayout: row.HomeLayout}, nil
}

var errTheme = fault.New(422, "bad_theme", "No such theme")

// SetPersonal saves a person's theming.
func (s *Service) SetPersonal(ctx context.Context, userID int64, p Personal) (Personal, error) {
	ok := false
	for _, t := range Themes {
		ok = ok || t == p.Theme
	}
	if !ok {
		return Personal{}, errTheme
	}
	if p.HomeLayout == "" {
		// A page loaded before the setting existed does not send it.
		cur, err := s.Personal(ctx, userID)
		if err != nil {
			return Personal{}, err
		}
		p.HomeLayout = cur.HomeLayout
	}
	if p.HomeLayout != HomeInstance && !ValidHome(p.HomeLayout) {
		return Personal{}, errHome
	}
	// Following the instance keeps no list of one's own: "reset" leaves
	// nothing behind to come back later.
	apps := Apps{Order: []string{}, Hidden: []string{}}
	if p.Apps.Custom {
		var err error
		if apps, err = p.Apps.clean(); err != nil {
			return Personal{}, err
		}
	}
	p.Primary = strings.ToLower(p.Primary)
	if p.Primary != "instance" && !ValidColor(p.Primary) {
		return Personal{}, errColor
	}
	if err := s.q.PutUserTheming(ctx, store.PutUserThemingParams{UserID: userID, Theme: p.Theme, DyslexiaFont: p.DyslexiaFont,
		PrimaryColor: p.Primary, AppCustom: p.Apps.Custom, AppOrder: apps.Order, AppHidden: apps.Hidden, HomeLayout: p.HomeLayout}); err != nil {
		return Personal{}, err
	}
	return s.Personal(ctx, userID)
}

// Effective is the theming for a person (userID 0: signed out, the
// instance's alone).
func (s *Service) Effective(ctx context.Context, userID int64) (Effective, error) {
	in, err := s.Instance(ctx)
	if err != nil {
		return Effective{}, err
	}
	e := Effective{Name: in.Name, Slogan: in.Slogan, Primary: in.Primary, ImprintURL: in.ImprintURL, PrivacyURL: in.PrivacyURL,
		Theme: "system", UserTheming: in.UserTheming, Apps: in.Apps, HomeLayout: in.HomeLayout, SigninDesign: in.SigninDesign, Background: Background{Kind: in.BackgroundKind, Color: in.BackgroundColor}}
	if e.Background.Kind == "image" {
		e.Background.Kind = "default" // until the image below is found
	}
	if v, ok := in.Images["background"]; ok && in.BackgroundKind == "image" {
		e.Background = Background{Kind: "image", Color: in.BackgroundColor, URL: ImagePath("background", v)}
	}
	if v, ok := in.Images["logo"]; ok {
		e.LogoURL = ImagePath("logo", v)
	}
	if v, ok := in.Images["logoheader"]; ok {
		e.LogoHeaderURL = ImagePath("logoheader", v)
	}
	if v, ok := in.Images["favicon"]; ok {
		e.FaviconURL = ImagePath("favicon", v)
	}
	if userID != 0 {
		p, err := s.q.GetUserTheming(ctx, userID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return Effective{}, err
		default:
			e.Theme, e.DyslexiaFont = p.Theme, p.DyslexiaFont
			// The order of the apps is layout, not colour: a person's own
			// holds whether or not admins allow their own colours.
			if p.AppCustom {
				e.Apps = Apps{Order: p.AppOrder, Hidden: p.AppHidden}
			}
			// Likewise which Home they open on.
			if p.HomeLayout != HomeInstance {
				e.HomeLayout = p.HomeLayout
			}
			if in.UserTheming && p.PrimaryColor != "instance" {
				e.Primary = p.PrimaryColor
			}
		}
	}
	if css := CSS(e); css != "" {
		e.StylesheetURL = "/api/v1/theming/theme.css?v=" + CSSVersion(css)
		if userID == 0 {
			// The instance's own, also for a signed-in visitor on a public
			// link's page (which is drawn in the instance's theming): the
			// stylesheet's address otherwise serves the visitor's own,
			// and the browser would keep it under the instance's version.
			e.StylesheetURL += "&for=instance"
		}
	}
	return e, nil
}

// Capabilities is the theming block of the OCS capabilities, as
// Nextcloud's theming app writes it: the phone and desktop apps colour
// themselves from it (the Android app reads color and the color-element
// values) and show the name, slogan and logo. URLs are absolute.
func Capabilities(e Effective, origin string) map[string]any {
	pal := PaletteOf(e.Primary)
	abs := func(p string) string {
		if p == "" {
			return ""
		}
		return origin + p
	}
	logo := abs(e.LogoURL)
	if logo == "" {
		// Hearth's own mark, which the admin screen shows as the logo in use.
		logo = origin + "/favicon.svg"
	}
	header := abs(e.LogoHeaderURL)
	if header == "" {
		header = logo
	}
	favicon := abs(e.FaviconURL)
	if favicon == "" {
		favicon = origin + "/favicon.svg"
	}
	bg, plain := e.Background.Color, true
	if e.Background.Kind == "image" {
		bg, plain = abs(e.Background.URL), false
	}
	return map[string]any{
		"name": e.Name, "url": origin, "slogan": e.Slogan,
		"color": pal.Brand, "color-text": pal.BrandText,
		"color-element": pal.Accent, "color-element-bright": pal.Accent, "color-element-dark": pal.DarkAccent,
		"logo": logo, "logoheader": header, "favicon": favicon,
		"background": bg, "background-text": e.pageText(), "background-plain": plain,
		"background-default": e.Background.Kind == "default",
		"imprintUrl":         e.ImprintURL, "privacyUrl": e.PrivacyURL,
	}
}
