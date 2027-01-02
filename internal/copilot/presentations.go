package copilot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/copilot/tool"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/figures"
	"hearth/internal/files"
	"hearth/internal/jobs"
	"hearth/internal/kv"
	reportcompose "hearth/internal/reports/compose"
	"hearth/internal/slides/compose"
	"hearth/internal/slides/draw"
	"hearth/internal/slides/layout"
	"hearth/internal/slides/poster"
	"hearth/internal/slides/postercompose"
	"hearth/internal/slides/pptx"
	slideprompt "hearth/internal/slides/prompt"
	"hearth/internal/slides/spec"
	"hearth/internal/svgsafe"
)

// Presentations the Copilot makes (docs/plans/copilot-decks.md, step P2).
//
// make_presentation (internal/copilot/tools/presentations) reads the
// material as the person and calls Start (chatPresentations, bound to the
// chat and its person, as chatPictures is): the request is kept in
// copilot_presentations and a job in the "slides" lane makes it
// (MakePresentation), while the answer goes on streaming. The job writes
// each step's state (internal/slides/compose) to Valkey for a day and
// tells the person's open tabs on the live event stream; a reload or a
// second tab reads the state (Presentation). A restart is a lease running
// out: another instance takes the job and carries on from the state in
// Valkey. When the last slide is in, the .pptx is written into the row.
//
// It stays with the chat until the person saves it into Files
// (SavePresentation: their click is the yes), as figures do (Maintainer,
// 2026-11-27).

// Lane and job of presentations.
const (
	SlidesLane       = "slides"
	PresentationKind = "copilot.presentation"
	// SlidesLaneWidth is how many presentations are made at once across
	// instances; slideWidth how many slide calls one makes at once (the
	// plan's 8: the proxy and the provider take that many side by side).
	SlidesLaneWidth = 4
	slideWidth      = 8
	// defaultSlides is how many slides a presentation has when the person
	// names no number (Studio's default length in another app too).
	defaultSlides = 10
	// defaultSections is a report's when the person names no number;
	// defaultPanels an infographic's.
	defaultSections = 6
	defaultPanels   = 4
	// PresentationTimeout bounds one presentation's job.
	PresentationTimeout = 10 * time.Minute
	// stateTTL is how long a presentation's live state is kept in Valkey.
	stateTTL = 24 * time.Hour
	// EventPresentation is the live event a presentation's every step
	// sends to its person's tabs (data: PresentationView).
	EventPresentation = "copilot_presentation"
)

// presentationRequest is what the job makes a presentation from, as kept
// in the row: the person's request and the material read as them when
// they asked.
type presentationRequest struct {
	Model   string               `json:"model"`
	Author  string               `json:"author"`
	Brief   slideprompt.Brief    `json:"brief"`
	Answer  string               `json:"answer,omitempty"`
	Sources []slideprompt.Source `json:"sources"`
	Cited   []spec.Source        `json:"cited"`
	// Accent is the organisation's colour when it was asked for, so the
	// presentation keeps its look when Theming changes later; Logo its
	// logo then, kept with the presentation (art.go).
	Accent string      `json:"accent,omitempty"`
	Logo   *spec.Image `json:"logo,omitempty"`
	// Pictures are the person's pictures it may show, read as them when
	// they asked; ImageModel is the image model that may make pictures
	// for it ("" none), and Figures whether figures can be drawn (the
	// picture engine draws their PNG copies).
	Pictures   []offeredPicture `json:"pictures,omitempty"`
	ImageModel string           `json:"image_model,omitempty"`
	// Style and Orientation are an infographic's (poster.Styles,
	// poster.Canvases).
	Style       string `json:"style,omitempty"`
	Orientation string `json:"orientation,omitempty"`
	Figures     bool   `json:"figures,omitempty"`
}

// look is the presentation's look beyond its theme.
func (r presentationRequest) look() layout.Look { return layout.Look{Accent: r.Accent, Logo: r.Logo} }

// job is the request as compose takes it, without its art (what lays it
// out and draws it from the state).
func (r presentationRequest) job(theme string) compose.Job {
	return compose.Job{Model: r.Model, Brief: r.Brief, Answer: r.Answer, Sources: r.Sources, Cited: r.Cited, Theme: theme, Look: r.look(), Width: slideWidth}
}

// composeJob is the job that makes presentation id: the request with the
// pictures and figures it may have.
func (s *Service) composeJob(id int64, r presentationRequest, theme string) compose.Job {
	j := r.job(theme)
	if s.images == nil {
		return j
	}
	j.Art = slideArt{s: s, id: id, req: r, theme: theme}
	for _, p := range r.Pictures {
		j.Offer.Pictures = append(j.Offer.Pictures, p.Picture)
	}
	if r.ImageModel != "" {
		j.Offer.Generate = madePictures
	}
	if r.Figures {
		j.Offer.Figures = figures.Types
	}
	return j
}

// chatPresentations is tool.Presentations for one chat of one person.
type chatPresentations struct {
	s          *Service
	chat, user int64
	model      string
	author     string
	// imageModel is this turn's image model (tn.settings[SettingImageModel]:
	// "" when none is set or the person switched pictures off), the only
	// one a presentation, a report or a change from the chat makes
	// pictures with; question
	// the person's question the tool was called for.
	imageModel string
	question   string
}

// maxMaterial bounds the material's text, shared fairly among its
// sources (Start): about 15 000 words, what another app's measured runs read.
const maxMaterial = 60_000

// Start keeps the request with the chat, with the person's pictures read
// as them and the organisation's logo, and starts its job.
func (c chatPresentations) Start(ctx context.Context, r tool.PresentationRequest) (tool.PresentationStarted, error) {
	if c.s.jobs == nil {
		return tool.PresentationStarted{}, fault.New(503, "presentations_off", "Presentations cannot be made on this server")
	}
	kind, theme := "presentation", r.Theme
	switch r.Kind {
	case "report":
		// A report has the organisation's look and no theme.
		kind, theme = "report", ""
	case "infographic":
		// An infographic's look is its style (kept in the theme column).
		kind, theme = "infographic", ""
	}
	if theme == "" || !namesTheme(c.question, theme) {
		// A look only when the person named it: the model chose one
		// unasked even when its parameter said not to (live, "amber" for
		// bees, twice). The card's picker changes it in a moment.
		theme = spec.DefaultTheme
	}
	if !spec.KnownTheme(theme) {
		return tool.PresentationStarted{}, tool.Refuse("theme is one of " + strings.Join(spec.ThemeIDs(), ", "))
	}
	if len(r.Pictures) > 0 && c.s.images == nil {
		return tool.PresentationStarted{}, tool.Refuse("pictures cannot go on slides on this server (it has no picture engine); leave them out")
	}
	// A number the person named is held to (the outline is asked for
	// exactly so many, and topped up when it gives fewer); none named:
	// about ten.
	slides, exact := min(max(r.Slides, 3), compose.MaxSlides), r.Slides > 0
	switch r.Kind {
	case "report":
		slides = min(max(r.Slides, 1), reportcompose.MaxSections)
	case "infographic":
		slides = min(max(r.Slides, poster.MinSections), poster.MaxSections)
	}
	switch {
	case !exact && r.Kind == "report":
		slides = defaultSections
	case !exact && r.Kind == "infographic":
		slides = defaultPanels
	case !exact:
		slides = defaultSlides
	}
	req := presentationRequest{Model: c.model, Author: c.author, Answer: clip(r.Answer, maxMaterial/3), Accent: c.s.accent(ctx),
		Brief: slideprompt.Brief{Subject: r.Subject, Slides: slides, Exact: exact, Notes: r.Notes}}
	if r.Kind == "infographic" {
		req.Style, req.Orientation = r.Style, r.Orientation
		// A style only when the person named it, as a presentation's
		// theme (the model picks one unasked otherwise).
		if !slices.Contains(poster.Styles(), req.Style) || !namesStyle(c.question, req.Style) {
			req.Style = "organisation"
		}
		if _, ok := poster.CanvasNamed(req.Orientation); !ok {
			req.Orientation = "landscape"
		}
	}
	share := maxMaterial - len(req.Answer)
	if n := len(r.Material); n > 0 {
		share /= n
	}
	for _, m := range r.Material {
		text := m.Text
		if text == "" {
			text = m.Detail
		}
		req.Sources = append(req.Sources, slideprompt.Source{Number: m.Number, Title: m.Title, Text: clip(text, share)})
		req.Cited = append(req.Cited, spec.Source{Number: m.Number, Title: clip(m.Title, 170), Detail: clip(m.Detail, 200), Link: c.s.absolute(m.Link)})
	}
	if c.s.images != nil {
		req.ImageModel, req.Figures = c.imageModel, true
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return tool.PresentationStarted{}, err
	}
	row, err := c.s.q.AddCopilotPresentation(ctx, store.AddCopilotPresentationParams{ChatID: c.chat, UserID: c.user, Key: pictureKey(), Kind: kind,
		Title: clip(r.Subject, 90), Theme: theme, Request: raw})
	if err != nil {
		return tool.PresentationStarted{}, err
	}
	started := tool.PresentationStarted{Key: row.Key}
	// The pictures and the logo are kept with the presentation, so its
	// row must be there first; the request then names them.
	var pics []pictureSource
	for _, p := range r.Pictures {
		pics = append(pics, pictureSource{name: p.Name, folder: p.Folder, open: p.Open})
	}
	req.Pictures, started.Skipped = c.s.keepPictures(ctx, row.ID, pics)
	req.Logo = c.s.keepLogo(ctx, row.ID)
	if len(req.Pictures) > 0 || req.Logo != nil {
		if raw, err = json.Marshal(req); err != nil {
			return started, err
		}
		if err := c.s.q.SetCopilotPresentationRequest(ctx, store.SetCopilotPresentationRequestParams{ID: row.ID, Request: raw}); err != nil {
			return started, err
		}
	}
	if _, err := c.s.jobs.EnqueueAt(ctx, PresentationKind, "presentation:"+strconv.FormatInt(row.ID, 10),
		presentationJob{ID: row.ID}, time.Now(), jobs.PriorityInteractive); err != nil {
		return started, err
	}
	return started, nil
}

// namesStyle reports whether the person's question names an infographic
// style ("sketch-note", or "sketch note").
func namesStyle(question, style string) bool {
	q := strings.ToLower(question)
	return strings.Contains(q, style) || strings.Contains(q, strings.ReplaceAll(style, "-", " "))
}

// namesTheme reports whether question names theme, by its id or its
// name ("the night theme", "in Classic"), as a word of its own.
func namesTheme(question, theme string) bool {
	words := strings.FieldsFunc(strings.ToLower(question), func(r rune) bool { return !unicode.IsLetter(r) })
	for _, t := range spec.Themes {
		if t.ID == theme {
			name := strings.ToLower(t.Name)
			return slices.Contains(words, t.ID) || slices.Contains(words, name)
		}
	}
	return false
}

// absolute is a link as a whole address: Hearth's own ("/files/...") with
// the server's origin, so it opens from a .pptx saved anywhere.
func (s *Service) absolute(link string) string {
	if strings.HasPrefix(link, "/") && s.docs.Origin != "" {
		return strings.TrimRight(s.docs.Origin, "/") + link
	}
	return link
}

// presentationJob is the job's payload.
type presentationJob struct {
	ID int64 `json:"id"`
}

// clip cuts s to at most n bytes at a rune boundary.
func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8Start(s[n]) {
		n--
	}
	return s[:n]
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// stateKey is where a presentation's live state is kept.
func stateKey(id int64) string {
	return kv.Prefix + "copilot:presentation:" + strconv.FormatInt(id, 10)
}

// MakePresentation is the job: it makes presentation id, carrying on from
// the state a stopped run saved.
func (s *Service) MakePresentation(ctx context.Context, raw json.RawMessage) error {
	var p presentationJob
	if err := json.Unmarshal(raw, &p); err != nil {
		return jobs.Permanent(err)
	}
	row, err := s.q.GetCopilotPresentation(ctx, p.ID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && row.Status != "building" {
		// The chat was deleted, or it is made already.
		return nil
	}
	if err != nil {
		return err
	}
	var req presentationRequest
	if err := json.Unmarshal(row.Request, &req); err != nil {
		return jobs.Permanent(err)
	}
	switch row.Kind {
	case "report":
		return s.makeReport(ctx, row, req)
	case "infographic":
		return s.makeInfographic(ctx, row, req)
	}
	state, err := s.liveState(ctx, row.ID)
	if err != nil {
		return err
	}
	if state.QueuedMS == 0 {
		// How long the job waited for its lane: Hearth's share between
		// the tool's answer and the outline call (performance.md).
		state.QueuedMS = max(time.Since(row.CreatedAt).Milliseconds(), 1)
	}
	job := s.composeJob(row.ID, req, row.Theme)
	save := func(st compose.State) error {
		if err := s.keepState(ctx, row.ID, st); err != nil {
			return err
		}
		s.tell(ctx, row, st)
		return nil
	}
	st, err := compose.Run(ctx, s.llm, job, state, save)
	if ctx.Err() != nil {
		// Stopped (a deploy): the lease runs out and another instance
		// carries on from the state kept.
		return ctx.Err()
	}
	if err != nil || st.Status == compose.StatusFailed {
		out, _ := json.Marshal(st)
		return s.q.FinishCopilotPresentation(context.WithoutCancel(ctx), store.FinishCopilotPresentationParams{ID: row.ID, Status: "failed", Title: st.Title, State: out})
	}
	data, err := s.writePresentation(ctx, row, req, st)
	if err != nil {
		return err
	}
	out, _ := json.Marshal(st)
	if err := s.q.FinishCopilotPresentation(ctx, store.FinishCopilotPresentationParams{ID: row.ID, Status: "done", Title: st.Title, State: out, File: data}); err != nil {
		return err
	}
	row.Status = "done"
	s.tell(ctx, row, st)
	return nil
}

// PresentationFailed hears that a presentation's, a report's or an
// infographic's job failed for good (its time ran out or its file could
// not be written, each time it was tried): what is still being made is
// marked failed, what was written of it kept, and the person's tabs are
// told, so its card ends in words instead of waiting for ever.
func (s *Service) PresentationFailed(ctx context.Context, raw json.RawMessage, _ error) {
	var p presentationJob
	if json.Unmarshal(raw, &p) != nil {
		return
	}
	row, err := s.q.GetCopilotPresentation(ctx, p.ID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && row.Status != "building" {
		return
	}
	if err == nil {
		err = s.failPresentation(ctx, row)
	}
	if err != nil && s.log != nil {
		s.log.ErrorContext(ctx, "copilot: presentation not marked failed", "presentation", p.ID, "err", err)
	}
}

// failPresentation marks a row still being made as failed, with the state
// its job had kept.
func (s *Service) failPresentation(ctx context.Context, row store.CopilotPresentation) error {
	const why = " could not be made: the server could not finish it. Ask for it again."
	// end keeps the state and tells the tabs.
	end := func(title string, st any, tell func()) error {
		if title == "" {
			title = row.Title
		}
		out, err := json.Marshal(st)
		if err != nil {
			return err
		}
		if err := s.q.FinishCopilotPresentation(ctx, store.FinishCopilotPresentationParams{ID: row.ID, Status: "failed", Title: title, State: out}); err != nil {
			return err
		}
		row.Status = "failed"
		tell()
		return nil
	}
	switch row.Kind {
	case "report":
		var st reportcompose.State
		if err := s.live(ctx, row.ID, &st); err != nil {
			return err
		}
		st.Status, st.Error = reportcompose.StatusFailed, "The report"+why
		return end(st.Title, st, func() { s.tellReport(ctx, row, st) })
	case "infographic":
		var st postercompose.State
		if err := s.live(ctx, row.ID, &st); err != nil {
			return err
		}
		var req presentationRequest
		_ = json.Unmarshal(row.Request, &req) // only for the card's shape
		st.Status, st.Error = postercompose.StatusFailed, "The infographic"+why
		return end(st.Head.Title, st, func() { s.tellInfographic(ctx, row, req, st) })
	}
	st, err := s.liveState(ctx, row.ID)
	if err != nil {
		return err
	}
	st.Status, st.Error = compose.StatusFailed, "The presentation"+why
	return end(st.Title, st, func() { s.tell(ctx, row, st) })
}

// writePresentation lays out every slide and writes the .pptx, with its
// pictures whole.
func (s *Service) writePresentation(ctx context.Context, row store.CopilotPresentation, req presentationRequest, st compose.State) ([]byte, error) {
	deck := st.Deck(req.job(row.Theme))
	scenes, _ := layout.Layout(deck, req.look())
	media, err := s.fullMedia(ctx, row.ID, scenes...)
	if err != nil {
		return nil, err
	}
	return pptx.Write(deck.Title, req.Author, scenes, row.CreatedAt, media)
}

// accent is the organisation's colour (Theming's primary), six hex
// digits, or "" when there is no Theming (tests): the default theme then
// draws in Hearth's own.
func (s *Service) accent(ctx context.Context) string {
	if s.accentOf == nil {
		return ""
	}
	return strings.ToUpper(strings.TrimPrefix(s.accentOf(ctx), "#"))
}

// keepState writes a presentation's or a report's live state to Valkey
// for a day.
func (s *Service) keepState(ctx context.Context, id int64, st any) error {
	if s.kv == nil {
		return nil
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return s.kv.Do(ctx, s.kv.B().Set().Key(stateKey(id)).Value(string(raw)).Ex(stateTTL).Build()).Error()
}

// liveState is the state kept for a presentation being made (empty when
// there is none yet).
func (s *Service) liveState(ctx context.Context, id int64) (compose.State, error) {
	var st compose.State
	return st, s.live(ctx, id, &st)
}

// live reads the state kept for a presentation or a report being made
// into st (left as it is when there is none yet).
func (s *Service) live(ctx context.Context, id int64, st any) error {
	if s.kv == nil {
		return nil
	}
	raw, err := s.kv.Do(ctx, s.kv.B().Get().Key(stateKey(id)).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, st)
}

// tell sends a presentation's view to its person's open tabs.
func (s *Service) tell(ctx context.Context, row store.CopilotPresentation, st compose.State) {
	if s.hub == nil {
		return
	}
	v := presentationView(row, st)
	v.Mine = true
	if err := s.hub.Publish(context.WithoutCancel(ctx), []int64{row.UserID}, nil, EventPresentation, v); err != nil && s.log != nil {
		s.log.Warn("copilot: presentation event", "err", err)
	}
}

// PresentationView is a presentation as the chat's card shows it.
type PresentationView struct {
	Key      string `json:"key"`
	Status   string `json:"status"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
	Theme    string `json:"theme"`
	Error    string `json:"error,omitempty"`
	// Note is what the person should know of a made presentation (fewer
	// slides than they named, and why).
	Note string `json:"note,omitempty"`
	// Outline is each slide's kind and title, as the outline arrived.
	Outline []OutlineLine `json:"outline"`
	// Slides is how each outlined slide stands, in order; when done, one
	// more entry is the sources slide (when any is cited).
	Slides []SlideState `json:"slides"`
	// Saved is the file it was saved as.
	Saved *int64 `json:"saved,omitempty"`
	// Mine is whether the viewer is its person (who may save it).
	Mine  bool       `json:"mine"`
	Times SlideTimes `json:"times"`
	// Themes are the looks it can be drawn in, for the card's picker.
	Themes []ThemeChoice `json:"themes"`
}

// ThemeChoice is one theme as the card's picker names it.
type ThemeChoice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// themeChoices are the themes, in the catalogue's order.
var themeChoices = func() []ThemeChoice {
	out := make([]ThemeChoice, len(spec.Themes))
	for i, t := range spec.Themes {
		out[i] = ThemeChoice{ID: t.ID, Name: t.Name}
	}
	return out
}()

// OutlineLine is one slide of the outline.
type OutlineLine struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
}

// SlideState is one slide's place in the card: Version changes whenever
// the slide's picture does, so the card asks for it again.
type SlideState struct {
	Ready   bool   `json:"ready"`
	Trimmed bool   `json:"trimmed,omitempty"`
	Failed  bool   `json:"failed,omitempty"`
	Sources bool   `json:"sources,omitempty"`
	Version string `json:"version,omitempty"`
	// Picture is how a picture slide's picture stands ("pending",
	// "failed"; "" when it is in or there is none).
	Picture string `json:"picture,omitempty"`
	// Notes are the slide's speaker notes, for the viewer.
	Notes string `json:"notes,omitempty"`
}

// SlideTimes are the run's times in milliseconds from its start.
type SlideTimes struct {
	// Queued is how long the job waited to start, from the request kept;
	// the rest are from the job's start.
	Queued     int64 `json:"queued,omitempty"`
	FirstByte  int64 `json:"first_byte,omitempty"`
	FirstLine  int64 `json:"first_line,omitempty"`
	Outline    int64 `json:"outline,omitempty"`
	FirstSlide int64 `json:"first_slide,omitempty"`
	Done       int64 `json:"done,omitempty"`
}

// slideVersion names a slide's picture by what is drawn on it: another
// picture, text or theme is another version.
func slideVersion(drawn any, theme string) string {
	raw, _ := json.Marshal(drawn)
	sum := sha256.Sum256(append(raw, theme...))
	return hex.EncodeToString(sum[:6])
}

// presentationView is the card's view of row in state st.
func presentationView(row store.CopilotPresentation, st compose.State) PresentationView {
	status := row.Status
	if status == "building" && st.Status == compose.StatusFailed {
		status = "failed"
	}
	title := st.Title
	if title == "" {
		title = row.Title
	}
	v := PresentationView{Key: row.Key, Status: status, Title: title, Subtitle: st.Subtitle, Theme: row.Theme, Error: st.Error, Note: st.Note,
		Saved: row.SavedFile, Outline: []OutlineLine{}, Slides: []SlideState{}, Themes: themeChoices,
		Times: SlideTimes{Queued: st.QueuedMS, FirstByte: st.FirstByteMS, FirstLine: st.FirstLineMS, Outline: st.OutlineMS, FirstSlide: st.FirstSlideMS, Done: st.DoneMS}}
	for _, l := range st.Outline {
		v.Outline = append(v.Outline, OutlineLine{Kind: string(l.Kind), Title: l.Title})
	}
	var req presentationRequest
	_ = json.Unmarshal(row.Request, &req)
	deck, written := st.Drawable(req.job(row.Theme))
	for i, sl := range st.Slides {
		state := SlideState{Ready: sl.Spec != nil, Trimmed: sl.Trimmed, Failed: sl.Failed}
		if sl.Picture != compose.PictureReady {
			state.Picture = sl.Picture
		}
		if written[i] {
			// The slide as drawn, its picture and theme with it: a new
			// picture or look is a new version the card fetches.
			state.Version = slideVersion(deck.Slides[i], row.Theme)
			state.Notes = sl.Spec.Notes
		}
		v.Slides = append(v.Slides, state)
	}
	if status == "done" {
		if cited := layout.Cited(st.Deck(req.job(row.Theme))); len(cited) > 0 {
			v.Slides = append(v.Slides, SlideState{Ready: true, Sources: true, Version: slideVersion([]any{cited, title, len(st.Slides)}, row.Theme)})
		}
	}
	return v
}

// errNoPresentation is a presentation the viewer may not see, or none.
var errNoPresentation = fault.New(404, "not_found", "There is no such presentation")

// presentationRow is a presentation by key for viewer, with its state:
// the row's when it is made, else the live one.
func (s *Service) presentationRow(ctx context.Context, viewer int64, key string) (store.CopilotPresentationByKeyRow, compose.State, error) {
	var st compose.State
	row, err := s.documentRow(ctx, viewer, key, "presentation", &st)
	return row, st, err
}

// documentRow is a presentation or a report (kind) by key for viewer,
// with its state read into st: the row's when it is made, else the live
// one. A key of the other kind is no such thing.
func (s *Service) documentRow(ctx context.Context, viewer int64, key, kind string, st any) (store.CopilotPresentationByKeyRow, error) {
	row, err := s.q.CopilotPresentationByKey(ctx, store.CopilotPresentationByKeyParams{Key: key, Viewer: viewer})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && row.Kind != kind {
		return row, errNoPresentation
	}
	if err != nil {
		return row, err
	}
	if row.Status == "building" {
		err = s.live(ctx, row.ID, st)
	} else if len(row.State) > 0 {
		err = json.Unmarshal(row.State, st)
	}
	return row, err
}

// asRow is the by-key row as the table's row.
func asRow(r store.CopilotPresentationByKeyRow) store.CopilotPresentation {
	return store.CopilotPresentation{ID: r.ID, ChatID: r.ChatID, UserID: r.UserID, Key: r.Key, Status: r.Status, Title: r.Title, Theme: r.Theme,
		Request: r.Request, State: r.State, File: r.File, Kind: r.Kind, SavedFile: r.SavedFile, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

// Presentation is a presentation as its card shows it, for its person or,
// while its chat is shared by link, for anyone signed in.
func (s *Service) Presentation(ctx context.Context, viewer int64, key string) (PresentationView, error) {
	row, st, err := s.presentationRow(ctx, viewer, key)
	if err != nil {
		return PresentationView{}, err
	}
	v := presentationView(asRow(row), st)
	v.Mine = row.Mine
	if !row.Mine {
		v.Saved = nil
	}
	return v, nil
}

// PresentationSlide is slide n (from 1) of a presentation as an SVG
// picture, drawn from its state (a slide is laid out and drawn in a few
// milliseconds, so nothing is kept but the slides' content); the sources
// slide is the one after the last.
func (s *Service) PresentationSlide(ctx context.Context, viewer int64, key string, n int) ([]byte, error) {
	row, st, err := s.presentationRow(ctx, viewer, key)
	if err != nil {
		return nil, err
	}
	var req presentationRequest
	if err := json.Unmarshal(row.Request, &req); err != nil {
		return nil, err
	}
	deck, written := st.Drawable(req.job(row.Theme))
	var scene layout.Scene
	switch {
	case n >= 1 && n <= len(written) && written[n-1]:
		scene, _ = layout.Slide(deck, n-1, req.look())
	case n == len(st.Slides)+1 && row.Status == "done":
		var ok bool
		if scene, ok = layout.Sources(deck, req.look()); !ok {
			return nil, errNoPresentation
		}
	default:
		return nil, fault.New(404, "not_found", "That slide is not written yet")
	}
	media, err := s.previewMedia(ctx, row.ID, scene)
	if err != nil {
		return nil, err
	}
	clean, _, err := svgsafe.Clean(draw.Still(scene, media))
	return clean, err
}

// PresentationFile is a made presentation's .pptx and its file name.
func (s *Service) PresentationFile(ctx context.Context, viewer int64, key string) ([]byte, string, error) {
	row, _, err := s.presentationRow(ctx, viewer, key)
	if err != nil {
		return nil, "", err
	}
	if row.Status != "done" || len(row.File) == 0 {
		return nil, "", fault.Conflict("not_ready", "The presentation is not made yet")
	}
	return row.File, fileName(row.Title), nil
}

// fileName is a presentation's file name from its title.
func fileName(title string) string { return documentName(title, "Presentation", ".pptx") }

// documentName is a made document's file name from its title, with ext.
func documentName(title, fallback, ext string) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r < 0x20 {
			return '-'
		}
		return r
	}, strings.TrimSpace(title))
	if name == "" {
		name = fallback
	}
	return clip(name, 120) + ext
}

// SavedPresentation is where a presentation was saved.
type SavedPresentation struct {
	ID   int64  `json:"id"`
	Path string `json:"path"`
}

// SavePresentation saves a made presentation into the person's files, in
// folder (their Copilot folder when ""), under its title or name, never over
// a file: a name taken gets a number. The person's click is the yes.
func (s *Service) SavePresentation(ctx context.Context, p Person, key, folder, name string) (SavedPresentation, error) {
	row, _, err := s.presentationRow(ctx, p.ID, key)
	if err != nil {
		return SavedPresentation{}, err
	}
	if !row.Mine {
		return SavedPresentation{}, errNoPresentation
	}
	if row.Status != "done" || len(row.File) == 0 {
		return SavedPresentation{}, fault.Conflict("not_ready", "The presentation is not made yet")
	}
	return s.saveDocument(ctx, p, row, folder, name, fileName(row.Title), ".pptx")
}

// saveDocument saves a made presentation or report (its file, of
// extension ext) into the person's files, in folder (their Copilot
// folder when "": saveFolder), as name (else suggested), never over a file: a name taken
// gets a number.
func (s *Service) saveDocument(ctx context.Context, p Person, row store.CopilotPresentationByKeyRow, folder, name, suggested, ext string) (SavedPresentation, error) {
	folder, err := s.saveFolder(ctx, p, folder)
	if err != nil {
		return SavedPresentation{}, err
	}
	if name == "" {
		name = suggested
	} else if !strings.HasSuffix(strings.ToLower(name), ext) {
		name += ext
	}
	base := strings.TrimSuffix(name, ext)
	for i := 1; i <= 50; i++ {
		target := path.Join(folder, name)
		n, _, err := s.files.Write(ctx, p.Files, target, bytes.NewReader(row.File), int64(len(row.File)), files.WriteOptions{IfNoneMatch: "*"})
		if errors.Is(err, files.ErrExists) || errors.Is(err, files.ErrPrecondition) {
			name = fmt.Sprintf("%s (%d)%s", base, i+1, ext)
			continue
		}
		if err != nil {
			return SavedPresentation{}, err
		}
		if err := s.q.SetCopilotPresentationSaved(ctx, store.SetCopilotPresentationSavedParams{ID: row.ID, UserID: p.ID, SavedFile: &n.ID}); err != nil {
			return SavedPresentation{}, err
		}
		return SavedPresentation{ID: n.ID, Path: n.Path}, nil
	}
	return SavedPresentation{}, fault.Conflict("exists", "Every name tried is taken; give it another name")
}
