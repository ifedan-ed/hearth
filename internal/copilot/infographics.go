package copilot

import (
	"context"
	"encoding/json"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/slides/poster"
	"hearth/internal/slides/postercompose"
	"hearth/internal/svgsafe"
)

// Infographics the Copilot makes (docs/plans/copilot-decks.md, step P7):
// a poster (internal/slides/poster) in the presentations' shape.
// make_infographic reads the material as the person and calls Start with
// Kind "infographic"; the row is a copilot_presentations row of that kind,
// its job the "slides" lane (MakePresentation hands it here), the live
// state in Valkey, and, when made, its PNG (drawn by the picture engine)
// in the row's file. The poster itself is drawn from the state on each
// view, in a few milliseconds, as a slide is. It stays with the chat
// until the person saves it.

// EventInfographic is the live event an infographic's every step sends to
// its person's tabs (data: InfographicView).
const EventInfographic = "copilot_infographic"

// posterScale is how many PNG pixels a poster unit is: twice
// the poster's own, sharp when zoomed into on a phone (another app's scale).
const posterScale = 2

// infographicJob is the request as postercompose takes it.
func infographicJob(r presentationRequest) postercompose.Job {
	j := postercompose.Job{Model: r.Model, Subject: r.Brief.Subject, Notes: r.Brief.Notes, Sections: r.Brief.Slides, Exact: r.Brief.Exact,
		Answer: r.Answer, Style: r.Style, Orientation: r.Orientation, Accent: r.Accent, Width: 6}
	for _, s := range r.Sources {
		j.Sources = append(j.Sources, postercompose.Source{Number: s.Number, Title: s.Title, Text: s.Text})
	}
	return j
}

// makeInfographic is the job for an infographic: it makes it, carrying on
// from a stopped run's state, and keeps its PNG (or, with no picture
// engine, its SVG) in the row.
func (s *Service) makeInfographic(ctx context.Context, row store.CopilotPresentation, req presentationRequest) error {
	var state postercompose.State
	if err := s.live(ctx, row.ID, &state); err != nil {
		return err
	}
	save := func(st postercompose.State) error {
		if err := s.keepState(ctx, row.ID, st); err != nil {
			return err
		}
		s.tellInfographic(ctx, row, req, st)
		return nil
	}
	started := time.Now()
	st, err := postercompose.Run(ctx, s.llm, infographicJob(req), state, save)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	out, _ := json.Marshal(st)
	if err != nil || st.Status == postercompose.StatusFailed || st.Poster == nil {
		return s.q.FinishCopilotPresentation(context.WithoutCancel(ctx), store.FinishCopilotPresentationParams{ID: row.ID, Status: "failed", Title: st.Head.Title, State: out})
	}
	svg, err := s.posterSVG(req, st)
	if err != nil {
		return err
	}
	file := svg
	if s.images != nil {
		d, _ := poster.CanvasNamed(req.Orientation)
		if file, err = s.rasterSVG(ctx, svg, int(d.Width)*posterScale); err != nil {
			return err
		}
	}
	if err := s.q.FinishCopilotPresentation(ctx, store.FinishCopilotPresentationParams{ID: row.ID, Status: "done", Title: st.Head.Title, State: out, File: file}); err != nil {
		return err
	}
	if s.log != nil {
		s.log.Debug("copilot: infographic made", "ms", time.Since(started).Milliseconds())
	}
	row.Status = "done"
	s.tellInfographic(ctx, row, req, st)
	return nil
}

// posterSVG is the made poster drawn, through svgsafe as every SVG Hearth
// serves as its own.
func (s *Service) posterSVG(req presentationRequest, st postercompose.State) ([]byte, error) {
	if st.Poster == nil {
		return nil, fault.Conflict("not_ready", "The infographic is not made yet")
	}
	// The poster's title is not part of its JSON (poster.Poster.Title is
	// the caller's): it comes back from the outline's head.
	p := *st.Poster
	p.Title = st.Head.Title
	d, err := poster.DrawIn(p, req.Style, req.Orientation, req.Accent)
	if err != nil {
		return nil, err
	}
	clean, _, err := svgsafe.Clean([]byte(d.SVG))
	return clean, err
}

// InfographicView is an infographic as the chat's card shows it.
type InfographicView struct {
	Key      string   `json:"key"`
	Status   string   `json:"status"`
	Title    string   `json:"title"`
	Error    string   `json:"error,omitempty"`
	Sections []string `json:"sections"`
	// Written is how many sections are written; Trimmed how many points
	// were left out to fit.
	Written int `json:"written"`
	Trimmed int `json:"trimmed,omitempty"`
	// Width and Height are the poster's, for the card's picture's shape;
	// File is the saved file's kind ("png", or "svg" with no engine).
	Width  float64          `json:"width"`
	Height float64          `json:"height"`
	File   string           `json:"file,omitempty"`
	Saved  *int64           `json:"saved,omitempty"`
	Mine   bool             `json:"mine"`
	Times  InfographicTimes `json:"times"`
}

// InfographicTimes are an infographic's times from the job's start, in
// milliseconds.
type InfographicTimes struct {
	FirstLine    int64 `json:"first_line,omitempty"`
	Outline      int64 `json:"outline,omitempty"`
	FirstSection int64 `json:"first_section,omitempty"`
	Done         int64 `json:"done,omitempty"`
}

func infographicView(row store.CopilotPresentation, req presentationRequest, st postercompose.State) InfographicView {
	status := row.Status
	if status == "building" && st.Status == postercompose.StatusFailed {
		status = "failed"
	}
	title := st.Head.Title
	if title == "" {
		title = row.Title
	}
	c, _ := poster.CanvasNamed(req.Orientation)
	v := InfographicView{Key: row.Key, Status: status, Title: title, Error: st.Error, Sections: []string{}, Trimmed: st.Trimmed,
		Width: c.Width, Height: c.Height, Saved: row.SavedFile,
		Times: InfographicTimes{FirstLine: st.FirstLineMS, Outline: st.OutlineMS, FirstSection: st.FirstSectionMS, Done: st.DoneMS}}
	for i, l := range st.Outline {
		v.Sections = append(v.Sections, l.Heading)
		if i < len(st.Sections) && st.Sections[i] != nil {
			v.Written++
		}
	}
	if status == "done" {
		v.File = fileKind(row.File)
	}
	return v
}

// fileKind is "png" for a PNG, else "svg".
func fileKind(b []byte) string {
	if len(b) > 4 && string(b[1:4]) == "PNG" {
		return "png"
	}
	return "svg"
}

func (s *Service) tellInfographic(ctx context.Context, row store.CopilotPresentation, req presentationRequest, st postercompose.State) {
	if s.hub == nil {
		return
	}
	v := infographicView(row, req, st)
	v.Mine = true
	if err := s.hub.Publish(context.WithoutCancel(ctx), []int64{row.UserID}, nil, EventInfographic, v); err != nil && s.log != nil {
		s.log.Warn("copilot: infographic event", "err", err)
	}
}

// infographicRow is an infographic by key for viewer, with its request
// and state.
func (s *Service) infographicRow(ctx context.Context, viewer int64, key string) (store.CopilotPresentationByKeyRow, presentationRequest, postercompose.State, error) {
	var st postercompose.State
	var req presentationRequest
	row, err := s.documentRow(ctx, viewer, key, "infographic", &st)
	if err == nil {
		err = json.Unmarshal(row.Request, &req)
	}
	return row, req, st, err
}

// Infographic is an infographic as its card shows it.
func (s *Service) Infographic(ctx context.Context, viewer int64, key string) (InfographicView, error) {
	row, req, st, err := s.infographicRow(ctx, viewer, key)
	if err != nil {
		return InfographicView{}, err
	}
	v := infographicView(asRow(row), req, st)
	v.Mine = row.Mine
	if !row.Mine {
		v.Saved = nil
	}
	return v, nil
}

// InfographicPicture is a made infographic drawn as SVG, the card's
// picture.
func (s *Service) InfographicPicture(ctx context.Context, viewer int64, key string) ([]byte, error) {
	_, req, st, err := s.infographicRow(ctx, viewer, key)
	if err != nil {
		return nil, err
	}
	return s.posterSVG(req, st)
}

// InfographicFile is a made infographic's file (its PNG), the file's name
// and media type.
func (s *Service) InfographicFile(ctx context.Context, viewer int64, key string) ([]byte, string, string, error) {
	row, _, _, err := s.infographicRow(ctx, viewer, key)
	if err != nil {
		return nil, "", "", err
	}
	if row.Status != "done" || len(row.File) == 0 {
		return nil, "", "", fault.Conflict("not_ready", "The infographic is not made yet")
	}
	if fileKind(row.File) == "png" {
		return row.File, documentName(row.Title, "Infographic", ".png"), "image/png", nil
	}
	return row.File, documentName(row.Title, "Infographic", ".svg"), "image/svg+xml", nil
}

// SaveInfographic saves a made infographic into the person's files (their
// click is the yes).
func (s *Service) SaveInfographic(ctx context.Context, p Person, key, folder, name string) (SavedPresentation, error) {
	row, _, _, err := s.infographicRow(ctx, p.ID, key)
	if err != nil {
		return SavedPresentation{}, err
	}
	if !row.Mine {
		return SavedPresentation{}, errNoPresentation
	}
	if row.Status != "done" || len(row.File) == 0 {
		return SavedPresentation{}, fault.Conflict("not_ready", "The infographic is not made yet")
	}
	ext := "." + fileKind(row.File)
	return s.saveDocument(ctx, p, row, folder, name, documentName(row.Title, "Infographic", ext), ext)
}
