package copilot

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/figures"
	"hearth/internal/reports/compose"
	"hearth/internal/reports/docx"
	rspec "hearth/internal/reports/spec"
	"hearth/internal/slides/layout"
	"hearth/internal/slides/spec"
)

// Reports the Copilot makes (docs/plans/copilot-decks.md, step P6): a
// Word report in the presentations' shape. make_report
// (internal/copilot/tools/presentations) reads the material as the person
// and calls Start with Report set; the row is a copilot_presentations row
// of kind "report" (its pictures in copilot_presentation_art, its job in
// the "slides" lane, which MakePresentation hands here), the live state
// in Valkey, the .docx in the row when made. It stays with the chat until
// the person saves it (SaveReport), as presentations do.

// reportSectionWidth is how many section calls one report makes at once.
const reportSectionWidth = 8

// EventReport is the live event a report's every step sends to its
// person's tabs (data: ReportView).
const EventReport = "copilot_report"

// reportJob is the request as reports' compose takes it, with the
// pictures and figures it may have.
func (s *Service) reportJob(id int64, r presentationRequest) compose.Job {
	j := compose.Job{Model: r.Model, Brief: r.Brief, Answer: r.Answer, Sources: r.Sources, Cited: r.Cited, Width: reportSectionWidth}
	if s.images == nil {
		return j
	}
	// Figures are drawn in the organisation's look, as the default
	// presentation theme is.
	j.Art = slideArt{s: s, id: id, req: r, theme: spec.DefaultTheme}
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

// makeReport is the job for a report: it makes it, carrying on from the
// state a stopped run saved, and writes the .docx into the row.
func (s *Service) makeReport(ctx context.Context, row store.CopilotPresentation, req presentationRequest) error {
	var state compose.State
	if err := s.live(ctx, row.ID, &state); err != nil {
		return err
	}
	if state.QueuedMS == 0 {
		state.QueuedMS = max(time.Since(row.CreatedAt).Milliseconds(), 1)
	}
	save := func(st compose.State) error {
		if err := s.keepState(ctx, row.ID, st); err != nil {
			return err
		}
		s.tellReport(ctx, row, st)
		return nil
	}
	st, err := compose.Run(ctx, s.llm, s.reportJob(row.ID, req), state, save)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	out, _ := json.Marshal(st)
	if err != nil || st.Status == compose.StatusFailed {
		return s.q.FinishCopilotPresentation(context.WithoutCancel(ctx), store.FinishCopilotPresentationParams{ID: row.ID, Status: "failed", Title: st.Title, State: out})
	}
	data, err := s.writeReport(ctx, row, req, st)
	if err != nil {
		return err
	}
	if err := s.q.FinishCopilotPresentation(ctx, store.FinishCopilotPresentationParams{ID: row.ID, Status: "done", Title: st.Title, State: out, File: data}); err != nil {
		return err
	}
	row.Status = "done"
	s.tellReport(ctx, row, st)
	return nil
}

// writeReport writes the report as a .docx, with its pictures whole and
// the organisation's look.
func (s *Service) writeReport(ctx context.Context, row store.CopilotPresentation, req presentationRequest, st compose.State) ([]byte, error) {
	r := st.Report(s.reportJob(row.ID, req))
	var keys []string
	if req.Logo != nil {
		keys = append(keys, req.Logo.Ref)
	}
	for _, sec := range r.Sections {
		for _, b := range sec.Blocks {
			if b.Image != nil {
				keys = append(keys, b.Image.Ref)
			}
		}
	}
	media, err := s.mediaOf(ctx, row.ID, keys)
	if err != nil {
		return nil, err
	}
	if media == nil {
		media = func(string) (layout.Media, bool) { return layout.Media{}, false }
	}
	return docx.Write(r, docx.Look{Accent: req.Accent, Logo: req.Logo, Author: req.Author, Date: row.CreatedAt}, media)
}

// ReportView is a report as the chat's card shows it.
type ReportView struct {
	Key      string `json:"key"`
	Status   string `json:"status"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
	Error    string `json:"error,omitempty"`
	Note     string `json:"note,omitempty"`
	// Sections are the outline's sections as they stand, in order.
	Sections []ReportSection `json:"sections"`
	Saved    *int64          `json:"saved,omitempty"`
	Mine     bool            `json:"mine"`
	Times    ReportTimes     `json:"times"`
}

// ReportSection is one section in the card: its heading, whether it is
// written, its first words (what the card shows under the heading), how
// many tables and figures it has, and whether it was made plain.
type ReportSection struct {
	Heading string `json:"heading"`
	Ready   bool   `json:"ready"`
	Failed  bool   `json:"failed,omitempty"`
	Lead    string `json:"lead,omitempty"`
	Tables  int    `json:"tables,omitempty"`
	Figures int    `json:"figures,omitempty"`
	// Picture is how its picture stands ("pending", "failed"; "" when in
	// or none).
	Picture string `json:"picture,omitempty"`
}

// ReportTimes are a report's times from the job's start, in
// milliseconds, for the live check.
type ReportTimes struct {
	Queued       int64 `json:"queued,omitempty"`
	FirstLine    int64 `json:"first_line,omitempty"`
	Outline      int64 `json:"outline,omitempty"`
	FirstSection int64 `json:"first_section,omitempty"`
	Done         int64 `json:"done,omitempty"`
}

// reportView is the card's view of row in state st.
func reportView(row store.CopilotPresentation, st compose.State) ReportView {
	status := row.Status
	if status == "building" && st.Status == compose.StatusFailed {
		status = "failed"
	}
	title := st.Title
	if title == "" {
		title = row.Title
	}
	v := ReportView{Key: row.Key, Status: status, Title: title, Subtitle: st.Subtitle, Error: st.Error, Note: st.Note, Saved: row.SavedFile,
		Sections: []ReportSection{}, Times: ReportTimes{Queued: st.QueuedMS, FirstLine: st.FirstLineMS, Outline: st.OutlineMS, FirstSection: st.FirstSectionMS, Done: st.DoneMS}}
	for i, l := range st.Outline {
		sec := ReportSection{Heading: l.Heading}
		if i < len(st.Sections) {
			got := st.Sections[i]
			if got.Picture != "ready" {
				sec.Picture = got.Picture
			}
			if got.Spec != nil {
				sec.Ready, sec.Failed, sec.Heading = true, got.Failed, got.Spec.Heading
				for _, b := range got.Spec.Blocks {
					switch b.Kind {
					case rspec.KindParagraph:
						if sec.Lead == "" {
							sec.Lead = lead(b.Text)
						}
					case rspec.KindTable:
						sec.Tables++
					case rspec.KindFigure, rspec.KindPicture:
						sec.Figures++
					}
				}
			}
		}
		v.Sections = append(v.Sections, sec)
	}
	return v
}

// lead is a paragraph's first words for the card, cut at a word with an
// ellipsis (the card shows two lines of it): clip cut "coordinated" to
// "coord" live.
func lead(text string) string {
	const most = 240
	r := []rune(text)
	if len(r) <= most {
		return text
	}
	cut := string(r[:most])
	if i := strings.LastIndexByte(cut, ' '); i > most/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:.") + "…"
}

// tellReport sends a report's view to its person's open tabs.
func (s *Service) tellReport(ctx context.Context, row store.CopilotPresentation, st compose.State) {
	if s.hub == nil {
		return
	}
	v := reportView(row, st)
	v.Mine = true
	if err := s.hub.Publish(context.WithoutCancel(ctx), []int64{row.UserID}, nil, EventReport, v); err != nil && s.log != nil {
		s.log.Warn("copilot: report event", "err", err)
	}
}

// reportRow is a report by key for viewer, with its state.
func (s *Service) reportRow(ctx context.Context, viewer int64, key string) (store.CopilotPresentationByKeyRow, compose.State, error) {
	var st compose.State
	row, err := s.documentRow(ctx, viewer, key, "report", &st)
	return row, st, err
}

// Report is a report as its card shows it, for its person or, while its
// chat is shared by link, for anyone signed in.
func (s *Service) Report(ctx context.Context, viewer int64, key string) (ReportView, error) {
	row, st, err := s.reportRow(ctx, viewer, key)
	if err != nil {
		return ReportView{}, err
	}
	v := reportView(asRow(row), st)
	v.Mine = row.Mine
	if !row.Mine {
		v.Saved = nil
	}
	return v, nil
}

// ReportFile is a made report's .docx and its file name.
func (s *Service) ReportFile(ctx context.Context, viewer int64, key string) ([]byte, string, error) {
	row, _, err := s.reportRow(ctx, viewer, key)
	if err != nil {
		return nil, "", err
	}
	if row.Status != "done" || len(row.File) == 0 {
		return nil, "", fault.Conflict("not_ready", "The report is not made yet")
	}
	return row.File, documentName(row.Title, "Report", ".docx"), nil
}

// SaveReport saves a made report into the person's files (their click is
// the yes), as SavePresentation does.
func (s *Service) SaveReport(ctx context.Context, p Person, key, folder, name string) (SavedPresentation, error) {
	row, _, err := s.reportRow(ctx, p.ID, key)
	if err != nil {
		return SavedPresentation{}, err
	}
	if !row.Mine {
		return SavedPresentation{}, errNoPresentation
	}
	if row.Status != "done" || len(row.File) == 0 {
		return SavedPresentation{}, fault.Conflict("not_ready", "The report is not made yet")
	}
	return s.saveDocument(ctx, p, row, folder, name, documentName(row.Title, "Report", ".docx"), ".docx")
}
