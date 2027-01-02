package office

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/orgpolicy"
	"hearth/internal/shares"
	"hearth/internal/watermark"
)

// The add-ins in the Hearth Office image (hearth-office-plugins,
// sdkjs-plugins/content) that Hearth configures when it opens a document.
const (
	// assistantGUID is AI Tools (content/hearth-ai), on for a signed-in
	// person while the admins have the editor's assistant on.
	assistantGUID = "asc.{3F6A1C9E-52B7-4D0A-8E4B-7A1D9C0F2B61}"
	// referencesGUID is References (content/hearth-references), for
	// signed-in people: it asks Hearth's page, at hearthOrigin.
	referencesGUID = "asc.{8D3C5B2A-1F4E-4A6B-9C7D-2E5F8A1B3C4D}"
	// zoteroGUID is the Zotero plugin (content/zotero, upstream's, kept in
	// the fork), given the person's own Zotero key.
	zoteroGUID = "asc.{BFC5D5C6-89DE-4168-9565-ABD8D1E48711}"
	// thesaurusGUID is the Thesaurus (content/hearth-thesaurus): offline
	// data in the image, so it is on for everyone, a link's visitor too.
	thesaurusGUID = "asc.{6E0B4F2D-7C1A-4E93-B8D5-2F4A9C3E1B70}"
	// proofingGUID is Spelling and grammar (content/hearth-proofing), for
	// signed-in people while Hearth has a LanguageTool server: it asks
	// Hearth's page, at hearthOrigin.
	proofingGUID = "asc.{A4C2E8F1-3B5D-4F7A-9E6C-1D8B2A5F3C90}"
	// speechGUID is Speech input (content/hearth-speech), for signed-in
	// people while Hearth reaches LiteLLM: Hearth's page records and
	// recognises (Dictate), the add-in only types the words.
	speechGUID = "asc.{C7D3A1B9-5E2F-4C8A-B6D4-9F1E3A7C5B28}"
)

// OpenRequest is what the web app asks for when a document opens.
type OpenRequest struct {
	FileID int64 `json:"fileId,omitempty" doc:"The file (a link's document is named by its path instead)"`
	// Mode: edit (when the person may) or view.
	Mode string `json:"mode" enum:"edit,view"`
	// Phone: the engine's phone editor where it has one.
	Phone bool `json:"phone,omitempty"`
	// Dark: the page is drawn dark now (for the person's "as Hearth"
	// theme).
	Dark bool `json:"dark,omitempty"`
	// App: the open is in Hearth's native apps (the web's lib/inApp.ts),
	// whose own top bar shows the file's name; the engine's header then
	// leaves it out, so the name is seen once.
	App bool `json:"app,omitempty"`
	// Page: send the engine's edit page with the session (page.go), for an
	// editor kept ready that will run it; only for editing on a computer.
	// It locks the file as an open does: ask only when the document opens.
	Page bool `json:"page,omitempty"`
	// At: the place in the document to open it at (mentions.go).
	At *OfficePlace `json:"at,omitempty"`
}

// OfficeSession is how the web app loads the editor: it posts Fields to Action
// in a frame, so the token never appears in an address.
type OfficeSession struct {
	// Action is the engine's page for this file, with WOPISrc.
	Action string `json:"action"`
	// Fields are the form's fields: access_token, access_token_ttl and the
	// editor's settings (docs_api_config).
	Fields map[string]string `json:"fields"`
	// EngineOrigin is the origin the editor's messages come from.
	EngineOrigin string `json:"engineOrigin"`
	FileID       int64  `json:"fileId"`
	Name         string `json:"name"`
	// Path is the file in the person's tree ("" for a link's visitor and
	// for a library's approved version).
	Path string `json:"path"`
	// Mode the editor was opened in: edit or view.
	Mode string `json:"mode" enum:"edit,view"`
	// CanEdit: the person could edit, had they asked.
	CanEdit bool `json:"canEdit"`
	// CanShare: the person may share the file with others.
	CanShare bool `json:"canShare"`
	// Secure: secure view (watermark, nothing leaves the editor).
	Secure bool `json:"secure"`
	// Page is the engine's edit page for this open, when asked for
	// (OpenRequest.Page) and the engine gave it; "" otherwise, and the
	// kept editor then posts Fields to Action itself.
	Page string `json:"page,omitempty"`
}

// Capabilities is what the web app needs to offer Office at all: which
// extensions open, whether the person may use it, the new-file format.
type Capabilities struct {
	Enabled bool `json:"enabled"`
	// SetUp: the server has Office, whether or not this person may use it.
	SetUp bool `json:"setUp"`
	// Extensions that open in Office for this person (lower case).
	Extensions []string `json:"extensions"`
	// Edit are those the engine edits (the rest open read only).
	Edit []string `json:"edit"`
	// Format of new documents: ooxml or odf.
	Format string `json:"format" enum:"ooxml,odf"`
	// Origin is the engine's origin as browsers reach it, so the web app
	// can connect to it before the editor's frame asks (and prime it).
	Origin string `json:"origin,omitempty"`
	// Prime: the web app may prepare the editor in the background
	// (the admins' switch).
	Prime bool `json:"prime"`
}

// Capabilities answers for a person (for a link's visitor: its owner).
// It never waits for the engine: it uses the discovery already read and,
// before the first read, the admins' list alone (starting a read in the
// background), so a slow engine never slows a page.
func (s *Service) Capabilities(ctx context.Context, userID int64) Capabilities {
	out := Capabilities{Extensions: []string{}, Edit: []string{}, Format: "ooxml"}
	set, err := s.current(ctx)
	if err != nil {
		return out
	}
	out.Format = set.DefaultFormat
	if set.ready() != nil {
		return out
	}
	out.SetUp = true
	if ok, err := s.mayUse(ctx, set, userID); err != nil || !ok {
		return out
	}
	d := s.kept()
	if d == nil || s.now().Sub(d.at) >= discoveryTTL {
		go s.Warm(context.WithoutCancel(ctx))
	}
	for _, e := range set.Extensions {
		if d == nil || d.can(e, "edit") || d.can(e, "view") {
			out.Extensions = append(out.Extensions, e)
		}
		if d == nil || d.can(e, "edit") {
			out.Edit = append(out.Edit, e)
		}
	}
	out.Enabled = len(out.Extensions) > 0
	if out.Enabled {
		if u, err := url.Parse(set.HearthOffice.URL); err == nil && u.Host != "" {
			out.Origin = u.Scheme + "://" + u.Host
		}
		out.Prime = set.PrimeEditor && out.Origin != ""
	}
	return out
}

// Warm reads the engine's discovery (at start, and when a page
// found none), so the first document opens without waiting for it.
func (s *Service) Warm(ctx context.Context) {
	if !s.warming.CompareAndSwap(false, true) {
		return
	}
	defer s.warming.Store(false)
	set, err := s.current(ctx)
	if err != nil || set.ready() != nil {
		return
	}
	if _, err := s.discovery(ctx, set); err != nil {
		s.log.WarnContext(ctx, "office: the engine's discovery could not be read", "err", err)
	}
}

// OpenForPerson opens a document for a signed-in person.
func (s *Service) OpenForPerson(ctx context.Context, person store.User, in OpenRequest) (OfficeSession, error) {
	set, err := s.current(ctx)
	if err != nil {
		return OfficeSession{}, err
	}
	if err := set.ready(); err != nil {
		return OfficeSession{}, err
	}
	if ok, err := s.mayUse(ctx, set, person.ID); err != nil || !ok {
		if err == nil {
			err = ErrNotAllowed
		}
		return OfficeSession{}, err
	}
	u := files.User{ID: person.ID, Username: person.Username, Guest: person.Kind == "guest"}
	nodes, err := s.files.ByIDs(ctx, u, []int64{in.FileID})
	if err != nil {
		return OfficeSession{}, err
	}
	var n files.Node
	approved := false
	switch {
	case len(nodes) == 0:
		// A library under content approval: its readers open the approved
		// version.
		if n, err = s.approvedNode(ctx, u, in.FileID); err != nil {
			return OfficeSession{}, err
		}
		approved = true
	case nodes[0].IsDir:
		return OfficeSession{}, files.ErrNotFound
	default:
		n = nodes[0]
	}
	name := person.DisplayName
	if name == "" {
		name = person.Username
	}
	a := &Access{Person: &person, User: u, Node: n, Settings: set,
		Grant: Grant{FileID: in.FileID, UserID: person.ID, Name: name, Approved: approved}}
	pers, err := s.personalRow(ctx, person.ID)
	if err != nil {
		return OfficeSession{}, err
	}
	sess, err := s.open(ctx, a, pers, in)
	if approved {
		// No place in Files, so no versions or sharing of it to show.
		sess.Path = ""
	}
	return sess, err
}

// OpenForLink opens a document through a public link for its visitor;
// item is the file's path inside the link ("/" for a link to one file),
// visitor a per-browser id and name what co-editors see.
func (s *Service) OpenForLink(ctx context.Context, l *shares.Link, item, visitor, name string, in OpenRequest) (OfficeSession, error) {
	set, err := s.current(ctx)
	if err != nil {
		return OfficeSession{}, err
	}
	if err := set.ready(); err != nil {
		return OfficeSession{}, err
	}
	if ok, err := s.mayUse(ctx, set, l.Share.OwnerID); err != nil || !ok {
		if err == nil {
			err = ErrNotAllowed
		}
		return OfficeSession{}, err
	}
	n, err := s.files.Stat(ctx, l.User, item)
	if err != nil {
		return OfficeSession{}, err
	}
	if n.IsDir {
		return OfficeSession{}, files.ErrIsDir
	}
	if item == "/" {
		// A link to one file: the file is the link's root, named as the
		// owner named it.
		n.Name = l.Root.Name
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 64 {
		name = "Guest"
	}
	if len(visitor) < 8 || len(visitor) > 64 {
		return OfficeSession{}, fault.Invalid("bad_visitor", "Reload the page")
	}
	in.FileID = n.ID
	a := &Access{Link: l, User: l.User, Node: n, Settings: set,
		Grant: Grant{FileID: n.ID, ShareID: l.Share.ID, Pass: shares.PasswordMark(l.Share), Visitor: visitor, Name: name + " (guest)"}}
	sess, err := s.open(ctx, a, store.UserOffice{Interface: "tabbed", Theme: "hearth"}, in)
	sess.Path = ""
	return sess, err
}

// open makes the token and the engine's open request for a.
func (s *Service) open(ctx context.Context, a *Access, pers store.UserOffice, in OpenRequest) (OfficeSession, error) {
	set := a.Settings
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(a.Node.Name), "."))
	if !contains(set.Extensions, ext) {
		return OfficeSession{}, ErrFileType
	}
	d, err := s.discovery(ctx, set)
	if err != nil {
		s.log.WarnContext(ctx, "office: discovery failed", "err", err)
		return OfficeSession{}, ErrUnavailable
	}
	// A file someone else checked out, or that must be checked out first,
	// opens to read: its save would be refused.
	canEdit := a.Node.Perm.Has(files.PermUpdate) && d.can(ext, "edit") && s.files.Changeable(ctx, a.User, a.Node) == nil
	edit := in.Mode == "edit" && canEdit
	var actions []string
	switch {
	case edit && in.Phone:
		actions = []string{"mobileEdit", "edit"}
	case edit:
		actions = []string{"edit"}
	case in.Phone:
		actions = []string{"mobileView", "view", "edit"}
	default:
		// An engine without a view action for a format shows it in its
		// editor, read only: the token, not the address, decides.
		actions = []string{"view", "edit"}
	}
	action, _, err := d.actionURL(ext, actions...)
	if err != nil {
		return OfficeSession{}, err
	}
	a.Grant.Write = edit
	a.CanWrite = edit
	if edit {
		if err := s.joinAuthors(ctx, a); err != nil {
			return OfficeSession{}, err
		}
	}
	token, ttl, err := s.issue(ctx, a.Grant)
	if err != nil {
		return OfficeSession{}, err
	}
	u, err := url.Parse(action)
	if err != nil {
		return OfficeSession{}, err
	}
	q := u.Query()
	q.Set("WOPISrc", WOPISrc(set, a.Node.ID))
	if in.At != nil {
		q.Set("actionlink", in.At.actionLink())
	}
	u.RawQuery = q.Encode()
	secure, text, err := s.secureView(ctx, a)
	if err != nil {
		return OfficeSession{}, err
	}
	dark := pers.Theme == "dark" || pers.Theme == "hearth" && in.Dark
	cfg, err := s.docsAPIConfig(ctx, set, pers, a.Person, look{dark: dark, app: in.App, secure: secure, mark: text, viewOnly: secure || hidesDownload(a)})
	if err != nil {
		return OfficeSession{}, err
	}
	fields := map[string]string{"access_token": token, "access_token_ttl": strconv.FormatInt(ttl, 10), "docs_api_config": cfg}
	mode := "view"
	if edit {
		mode = "edit"
	}
	sess := OfficeSession{Action: u.String(), Fields: fields, EngineOrigin: engineOrigin(d.public),
		FileID: a.Node.ID, Name: a.Node.Name, Path: a.Node.Path, Mode: mode, CanEdit: canEdit,
		CanShare: a.Person != nil && !a.User.Guest && a.Node.Perm.Has(files.PermShare), Secure: secure}
	if in.Page && edit && !in.Phone {
		// Without the page the open still works (the browser fetches it,
		// one round trip later), so a failure here is logged, not returned.
		if sess.Page, err = s.editPage(ctx, set, sess); err != nil {
			s.log.WarnContext(ctx, "office: the engine's edit page was not fetched", "file", a.Node.ID, "err", err)
		}
	}
	return sess, nil
}

// engineOrigin is the origin of the engine's public address, which its
// pages and messages come from.
func engineOrigin(public string) string {
	pub, _ := url.Parse(public)
	return pub.Scheme + "://" + pub.Host
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// look is how one open's editor is drawn, beside the person's own
// settings: the theme, the native app's frame, secure view's watermark.
type look struct {
	// dark: the editor's dark theme.
	dark bool
	// app: in Hearth's native apps (OpenRequest.App).
	app bool
	// secure: secure view, with mark as the watermark's text.
	secure bool
	mark   string
	// viewOnly: no download and no print: secure view, and a link that
	// hides the download.
	viewOnly bool
}

// hidesDownload says whether a document is opened through a link with
// "Hide download": the editor then offers no download, export or print,
// as Hearth's own page for the link does not. No watermark: that is secure
// view's.
func hidesDownload(a *Access) bool { return a.Link != nil && a.Link.Share.HideDownload }

// docsAPIConfig is Hearth Office's open settings (docs_api_config, merged
// by the engine's WOPI page into the editor's own configuration; the
// permissions it sets itself from CheckFileInfo come after, so this can
// only take rights away, never add them).
func (s *Service) docsAPIConfig(ctx context.Context, set OfficeSettings, pers store.UserOffice, person *store.User, l look) (string, error) {
	s.writeThemes(ctx)
	theme := "theme-hearth-light"
	if l.dark {
		theme = "theme-hearth-dark"
	}
	custom := map[string]any{
		"uiTheme": theme,
		// Every Save reaches Hearth at once (a version per Save), not only
		// when the last editor leaves.
		"forcesave":      true,
		"compactToolbar": pers.Interface == "compact",
		"hideRightMenu":  true,
		"feedback":       false,
		// A mention shares nothing by itself, and the editor does not say
		// it would.
		"mentionShare": false,
		// The editor's own X: Hearth's page has it send the last changes
		// before it goes (screens/office/closing.ts), so it does not ask
		// whether to drop them.
		"close": map[string]any{"hostSaves": true},
	}
	if l.app {
		// The app's own bar already shows the file's name (from the page's
		// title): the engine's header, on a phone its blue bar over the
		// document, keeps only its buttons (reader and edit, co-editors,
		// the menu). An engine setting, so no change to the engine.
		custom["toolbarHideFileName"] = true
	}
	if s.theming != nil {
		if inst, err := s.theming.Effective(ctx, 0); err == nil {
			custom["customer"] = map[string]any{"name": inst.Name, "www": s.origin}
			if logo := inst.LogoHeaderURL; logo != "" || inst.LogoURL != "" {
				if logo == "" {
					logo = inst.LogoURL
				}
				custom["logo"] = map[string]any{"image": s.origin + logo, "imageDark": s.origin + logo, "url": s.origin}
			}
		}
	}
	// No "what's new" tips over the document, and no name prompt: Hearth
	// knows who is editing (a link's visitor named themselves on Hearth's
	// page).
	custom["features"] = map[string]any{"featuresTips": false}
	custom["anonymous"] = map[string]any{"request": false}
	editor := map[string]any{"lang": "en-US", "customization": custom}
	plugins, err := s.addins(ctx, person)
	if err != nil {
		return "", err
	}
	editor["plugins"] = plugins
	cfg := map[string]any{"editorConfig": editor}
	if l.viewOnly {
		doc := map[string]any{"permissions": map[string]any{"download": false, "print": false}}
		if l.secure {
			doc["options"] = map[string]any{"watermark": watermarkShape(l.mark)}
		}
		cfg["document"] = doc
	}
	b, err := json.Marshal(cfg)
	return string(b), err
}

// addins is the editor's add-ins setting (editorConfig.plugins). The
// image's add-ins are background plugins that start by themselves, so each
// is told through its options (handed to it by the editor) whether it is
// on. Every add-in that needs Hearth asks Hearth's page (the top window)
// with the person's own session, so it gets Hearth's origin and is on for
// a signed-in person only (a link's visitor has no session; person is
// nil): the AI Tools while the admins have the editor's assistant on,
// References, Spelling and grammar while Hearth has a LanguageTool server,
// Speech input while Hearth reaches LiteLLM. The Thesaurus is offline and
// on for everyone. The Zotero plugin gets the person's own Zotero key, in
// their own open request only (never a co-editor's, never the document),
// read from the sealed key in their Office settings, the one place it is
// kept.
func (s *Service) addins(ctx context.Context, person *store.User) (map[string]any, error) {
	on, model, err := s.assistantOn(ctx)
	if err != nil {
		return nil, err
	}
	options := map[string]any{"all": map[string]any{}}
	autostart := []string{thesaurusGUID}
	hearth := map[string]any{"hearthOrigin": s.origin}
	off := map[string]any{"off": true}
	use := func(guid string, ok bool) {
		if ok {
			autostart = append(autostart, guid)
			options[guid] = hearth
		} else {
			options[guid] = off
		}
	}
	signedIn := person != nil
	use(assistantGUID, signedIn && on && model != "")
	use(referencesGUID, signedIn)
	use(proofingGUID, signedIn && s.proofing)
	use(speechGUID, signedIn && s.llmURL != "")
	if signedIn {
		zot := map[string]any{"hearth": true}
		if k := s.zoteroKey(ctx, person.ID); k != "" {
			zot["apiKey"] = k
		}
		options[zoteroGUID] = zot
	} else {
		options[zoteroGUID] = off
	}
	return map[string]any{"autostart": autostart, "options": options}, nil
}

// watermarkShape is the editor's watermark: the text in grey, large and
// diagonal, drawn over every page (the shape sdkjs's CWatermarkOnDraw
// reads). Its parts (who, when) stand on lines of their own, in letters
// small enough that an address or a date is not broken.
func watermarkShape(text string) map[string]any {
	lines := strings.Split(text, " · ")
	size := 36
	for _, l := range lines {
		// 160 mm across; a bold letter is about 0.2 mm wide per point.
		size = min(size, max(12, 780/max(1, utf8.RuneCountInString(l))))
	}
	pars := make([]any, len(lines))
	for i, l := range lines {
		pars[i] = map[string]any{"align": 2, "fill": []int{}, "linespacing": 1, "runs": []any{map[string]any{
			"text": l, "fill": []int{128, 128, 128}, "font-family": "Arial", "font-size": size, "bold": true,
			"italic": false, "strikeout": false, "underline": false,
		}}}
	}
	return map[string]any{
		"transparent": 0.3, "type": "rect", "width": 160, "height": 60, "rotate": -45,
		"margins": []int{0, 0, 0, 0}, "fill": []int{}, "stroke-width": 0, "stroke": []int{}, "align": 1,
		"paragraphs": pars,
	}
}

// SetPolicy wires in the people's policies, for the sharing policy's
// watermark in Office (O5). Called at start-up only; without it only the
// admins' Office watermark applies.
func (s *Service) SetPolicy(c *orgpolicy.Cache) { s.policy = c }

// policyMark is the sharing policy's watermark for a document opened
// view only (O5, orgpolicy.Sharing.OfficeMarked): through a link whose
// maker's policy marks links, the link; for a person whose policy marks
// views, their name and address. The same words and time as the PDFs' and
// pictures' (internal/watermark). The policy is the cache's (no
// statement once read).
func (s *Service) policyMark(ctx context.Context, a *Access) (string, bool, error) {
	if a.CanWrite {
		return "", false, nil
	}
	now := s.now()
	if l := a.Link; l != nil {
		if l.Policy.OfficeMarked() && l.Policy.WatermarkLinks {
			return watermark.Mark{Who: watermark.LinkWho(l.Share.ID, l.Share.ShareType == shares.TypeEmail, l.Share.WithText), At: now}.Text(), true, nil
		}
		return "", false, nil
	}
	if a.Person == nil || s.policy == nil {
		return "", false, nil
	}
	e, err := s.policy.For(ctx, a.Person.ID)
	if err != nil {
		return "", false, err
	}
	if !e.Sharing.OfficeMarked() || !e.Sharing.WatermarkViews {
		return "", false, nil
	}
	return watermark.Mark{Who: watermark.PersonWho(*a.Person), At: now}.Text(), true, nil
}

// secureView says whether a document opens in secure view for this person
// and with which text: the sharing policy's watermark first, else the
// admins' Office watermark. When that cannot be read the document does not
// open: it might be one that must not leave the editor.
func (s *Service) secureView(ctx context.Context, a *Access) (bool, string, error) {
	if text, ok, err := s.policyMark(ctx, a); err != nil || ok {
		return ok, text, err
	}
	w := a.Settings.Watermark
	if !w.Enabled {
		return false, "", nil
	}
	var personID int64
	if a.Person != nil {
		personID = a.Person.ID
	}
	on := w.All ||
		w.ReadOnly && !a.CanWrite ||
		w.Shares && (a.Node.MountKind == files.MountShare || a.Link != nil) ||
		w.Links && a.Link != nil ||
		w.HideDownload && a.Link != nil && a.Link.Share.HideDownload
	if !on {
		var err error
		if on, err = s.inGroups(ctx, personID, w.GroupIDs); err != nil {
			return false, "", err
		}
	}
	if !on && len(w.TagIDs) > 0 {
		tags, err := s.q.TagIDsOfFile(ctx, a.Node.ID)
		if err != nil {
			return false, "", err
		}
		on = slices.ContainsFunc(tags, func(t int64) bool { return slices.Contains(w.TagIDs, t) })
	}
	if !on {
		return false, "", nil
	}
	email := ""
	if a.Person != nil && a.Person.Email != nil {
		email = *a.Person.Email
	}
	text := strings.NewReplacer("{user}", a.Grant.Name, "{email}", email, "{date}", s.now().Format(time.DateOnly)).Replace(w.Text)
	return true, text, nil
}

// IsOfficeError says whether err is one of Office's own refusals (the web
// app shows those as they are).
func IsOfficeError(err error) bool {
	var f *fault.Error
	return errors.As(err, &f) && strings.HasPrefix(f.Code, "office_")
}

// EngineOrigin is the engine's origin as browsers reach it ("" when
// Office is off or not set up), for the page's security policy.
func (s *Service) EngineOrigin(ctx context.Context) string {
	set, err := s.current(ctx)
	if err != nil || set.ready() != nil {
		return ""
	}
	u, err := url.Parse(set.HearthOffice.URL)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}
