package tables

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	"hearth/internal/fault"
	formsvc "hearth/internal/forms"
)

// The Forms tools: read_form, make_form and add_questions. A form's
// answers are rows of its table: read_form gives their summary, and
// read_table the answers themselves.

var formAccess = tool.Access{Area: "forms", Check: "formsvc.Service as the person: Can edit on the form's table to read or change it; a new form is theirs (members only)"}

// askKinds are the question kinds the Copilot writes; a grid, a file or a
// ranking is made in Forms itself.
var askKinds = []string{formsvc.KindShort, formsvc.KindLong, formsvc.KindNumber, formsvc.KindEmail, formsvc.KindPhone, formsvc.KindDate,
	formsvc.KindTime, formsvc.KindSingle, formsvc.KindMultiple, formsvc.KindDropdown, formsvc.KindScale, formsvc.KindRating}

// questionsParam is the questions' schema, shared by make_form and
// add_questions.
var questionsParam = `"questions":{"type":"array","maxItems":` + strconv.Itoa(maxQuestions) + `,"items":{"type":"object","properties":{"title":{"type":"string"},` +
	`"kind":{"type":"string"},"choices":{"type":"array","items":{"type":"string"}},"required":{"type":"boolean"},"help":{"type":"string"}},"required":["title","kind"]}}`

// kindsLine is what the descriptions say of the kinds.
var kindsLine = "kind: " + strings.Join(askKinds, ", ") + "; choices for single, multiple and dropdown."

// form is the form the call's "form" names, as the person may manage it:
// its number, or its title among their forms (one only).
func (m module) form(ctx context.Context, c *tool.Call) (formsvc.Form, error) {
	a := actor(c.Person)
	want := c.Args.Str("form")
	if want == "" {
		return formsvc.Form{}, tool.Refuse("name the form (its number or title)")
	}
	id, err := strconv.ParseInt(want, 10, 64)
	if err != nil {
		list, err := m.Forms.List(ctx, a)
		if err != nil {
			return formsvc.Form{}, err
		}
		var hits []formsvc.Brief
		for _, f := range list {
			if strings.EqualFold(f.Title, want) {
				hits = append(hits, f)
			}
		}
		switch len(hits) {
		case 0:
			return formsvc.Form{}, tool.Refuse("no form called " + strconv.Quote(want) + "; read_form with no form lists them")
		case 1:
			id = hits[0].ID
		default:
			return formsvc.Form{}, tool.Refuse(fmt.Sprintf("%d forms are called %q; name one by its number", len(hits), want))
		}
	}
	f, err := m.Forms.Get(ctx, a, id)
	if err != nil {
		return f, err
	}
	c.Args["form"] = strconv.FormatInt(f.ID, 10)
	return f, nil
}

func (m module) readForm() *tool.Tool {
	return &tool.Tool{
		Name:        "read_form",
		Areas:       tool.Areas{tool.AreaFiles: tool.Whole},
		Title:       "Read a form",
		Description: "Without form: list the person's forms. With form (number or title): its questions, state and a summary of its responses; read_table on its table reads each response.",
		Params:      `{"type":"object","properties":{"form":{"type":"string"}}}`,
		Access:      formAccess, Parallel: true, Needs: m.formsOn,
		Timeout: 30 * time.Second, MaxResult: 16000,
		Label: func(a tool.Args) string {
			if f := a.Str("form"); f != "" {
				return "Reading the form " + f
			}
			return "Listing forms"
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			if c.Args.Str("form") == "" {
				return m.listForms(ctx, c)
			}
			f, err := m.form(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			var b strings.Builder
			fmt.Fprintf(&b, "Form %d, %s (%s, for %s; %d responses; answers in table %d; filled in at %s)\n", f.ID, f.Title, f.Settings.State,
				strings.ReplaceAll(f.Settings.Audience, "_", " "), f.Answers, f.TableID, f.Address)
			if f.Description != "" {
				b.WriteString(tool.Clip(f.Description, 1000) + "\n")
			}
			sum, err := m.Forms.Summary(ctx, actor(c.Person), f.ID)
			if fe, ok := errors.AsType[*fault.Error](err); ok {
				// Rows read by their makers only: the questions, no figures.
				fmt.Fprintf(&b, "(No summary: %s.)\n", fe.Message)
				err = nil
			}
			if err != nil {
				return tool.Result{}, err
			}
			byID := map[string]formsvc.QuestionSum{}
			for _, q := range sum.Questions {
				byID[q.ID] = q
			}
			for i, q := range f.Body.Questions() {
				fmt.Fprintf(&b, "%d. %s (%s", i+1, q.Title, q.Kind)
				if q.Required {
					b.WriteString(", required")
				}
				if len(q.Choices) > 0 {
					b.WriteString(": " + strings.Join(q.Choices, ", "))
				}
				b.WriteString(")")
				if s, ok := byID[q.ID]; ok {
					b.WriteString(" " + sumLine(s))
				}
				b.WriteString("\n")
			}
			if sum.Quiz != nil {
				fmt.Fprintf(&b, "Quiz: %d scored, mean %.1f of %d (least %d, most %d)\n", sum.Quiz.Scored, sum.Quiz.Mean, sum.Quiz.Points, sum.Quiz.Least, sum.Quiz.Most)
			}
			return tool.Result{Text: b.String(), Note: tool.Count(int(f.Answers), "response"), Link: formLink(f.ID)}, nil
		},
	}
}

// sumLine is a question's answers in figures, after its line.
func sumLine(s formsvc.QuestionSum) string {
	parts := []string{fmt.Sprintf("answered %d", s.Answered)}
	for _, c := range s.Counts {
		parts = append(parts, fmt.Sprintf("%s %d", c.Value, c.N))
	}
	for _, r := range s.Rows {
		var cs []string
		for _, c := range r.Counts {
			cs = append(cs, fmt.Sprintf("%s %d", c.Value, c.N))
		}
		parts = append(parts, r.Row+": "+strings.Join(cs, ", "))
	}
	if s.Mean != nil {
		parts = append(parts, fmt.Sprintf("mean %.2f", *s.Mean))
	}
	if s.Least != nil && s.Most != nil {
		parts = append(parts, fmt.Sprintf("from %g to %g", *s.Least, *s.Most))
	}
	for _, r := range s.Ranks {
		parts = append(parts, fmt.Sprintf("%s placed %.1f", r.Value, r.Mean))
	}
	if len(s.Latest) > 0 {
		parts = append(parts, "latest: "+strings.Join(s.Latest, " | "))
	}
	if len(s.Other) > 0 {
		parts = append(parts, "other: "+strings.Join(s.Other, " | "))
	}
	return "[" + tool.Clip(strings.Join(parts, "; "), 1500) + "]"
}

// listForms is read_form with no form: the forms the person manages.
func (m module) listForms(ctx context.Context, c *tool.Call) (tool.Result, error) {
	list, err := m.Forms.List(ctx, actor(c.Person))
	if err != nil {
		return tool.Result{}, err
	}
	if len(list) == 0 {
		return tool.Result{Text: "They have no forms.", Note: "none"}, nil
	}
	var lines []string
	for i, f := range list {
		if i == 100 {
			lines = append(lines, fmt.Sprintf("... and %d more", len(list)-100))
			break
		}
		lines = append(lines, fmt.Sprintf("Form %d, %s: %s, %d responses, changed %s", f.ID, f.Title, f.State, f.Answers, when(c, f.ModifiedAt)))
	}
	return tool.Result{Text: strings.Join(lines, "\n"), Note: tool.Count(len(list), "form"), Link: "/forms"}, nil
}

// newQuestion is a question as the model gives it.
type newQuestion struct {
	Title    string   `json:"title"`
	Kind     string   `json:"kind"`
	Choices  []string `json:"choices"`
	Required bool     `json:"required"`
	Help     string   `json:"help"`
}

// questions reads the call's questions as the form's, with ids no
// question of have has, checked as Forms checks a saved form.
func questions(c *tool.Call, have formsvc.Body) ([]formsvc.Question, error) {
	var given []newQuestion
	if err := decode(c.Args, "questions", "a list of {title, kind, choices, required, help}", &given); err != nil {
		return nil, err
	}
	if len(given) == 0 || len(given) > maxQuestions {
		return nil, tool.Refuse(fmt.Sprintf("give 1 to %d questions", maxQuestions))
	}
	used := map[string]bool{}
	for _, q := range have.Questions() {
		used[q.ID] = true
	}
	next := 1
	out := make([]formsvc.Question, 0, len(given))
	for _, g := range given {
		kind := strings.ToLower(strings.TrimSpace(g.Kind))
		if !slices.Contains(askKinds, kind) {
			return nil, tool.Refuse(g.Title + ": " + kindsLine)
		}
		for used["c"+strconv.Itoa(next)] {
			next++
		}
		id := "c" + strconv.Itoa(next)
		used[id] = true
		out = append(out, formsvc.Question{ID: id, Kind: kind, Title: g.Title, Choices: g.Choices, Required: g.Required, Help: g.Help})
	}
	return out, nil
}

// checked is body as Forms would save it, or Forms' own refusal.
func checked(body formsvc.Body) (formsvc.Body, error) {
	if err := body.Check(); err != nil {
		if fe, ok := errors.AsType[*fault.Error](err); ok {
			return body, tool.Refuse(fe.Message)
		}
		return body, err
	}
	return body, nil
}

// questionLines are questions for a card, one a line.
func questionLines(qs []formsvc.Question) string {
	lines := make([]string, len(qs))
	for i, q := range qs {
		l := q.Title + " (" + q.Kind
		if q.Required {
			l += ", required"
		}
		if len(q.Choices) > 0 {
			l += ": " + strings.Join(q.Choices, ", ")
		}
		lines[i] = l + ")"
	}
	return strings.Join(lines, "\n")
}

func (m module) makeForm() *tool.Tool {
	return &tool.Tool{
		Name:        "make_form",
		Areas:       tool.Areas{tool.AreaFiles: tool.Whole},
		Title:       "Make a form",
		Kind:        tool.Action,
		Description: "Make a new form in Forms with its questions, as a draft (opened for answers in Forms). " + kindsLine,
		Params:      `{"type":"object","properties":{"title":{"type":"string"},"description":{"type":"string"},` + questionsParam + `},"required":["title","questions"]}`,
		Access:      formAccess, Needs: m.formsOn, Timeout: 30 * time.Second, MaxResult: 1000,
		Label: func(a tool.Args) string { return "Making the form " + a.Str("title") },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			title, body, err := planForm(c)
			if err != nil {
				return tool.Proposal{}, err
			}
			fields := []tool.ActionField{{Label: "Title", Value: title}}
			if d := strings.TrimSpace(c.Args.Raw("description")); d != "" {
				fields = append(fields, tool.ActionField{Label: "Description", Value: d})
			}
			qs := body.Sections[0].Questions
			fields = append(fields, tool.ActionField{Label: tool.Count(len(qs), "question"), Value: questionLines(qs)},
				tool.ActionField{Label: "State", Value: "draft: opened for answers in Forms"})
			return tool.Proposal{Summary: "Make the form " + title, Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			title, body, err := planForm(c)
			if err != nil {
				return tool.Result{}, err
			}
			a := actor(c.Person)
			f, err := m.Forms.Create(ctx, a, title)
			if err != nil {
				return tool.Result{}, err
			}
			made := f.ID
			if f, err = m.Forms.Save(ctx, a, f.ID, f.Version, f.Title, strings.TrimSpace(c.Args.Raw("description")), body); err != nil {
				return tool.Result{}, tool.Partly(fmt.Sprintf("form %d is made, but its questions are not saved", made), err)
			}
			return tool.Result{Text: fmt.Sprintf("Done: made form %d, %s, with %s, as a draft; its answers go to table %d.", f.ID, f.Title,
				tool.Count(len(body.Sections[0].Questions), "question"), f.TableID), Note: "made " + f.Title, Link: formLink(f.ID)}, nil
		},
	}
}

// planForm checks make_form's title and questions.
func planForm(c *tool.Call) (string, formsvc.Body, error) {
	title := strings.TrimSpace(c.Args.Str("title"))
	if title == "" || len([]rune(title)) > 200 {
		return "", formsvc.Body{}, tool.Refuse("the form needs a title of 1 to 200 characters")
	}
	qs, err := questions(c, formsvc.Body{})
	if err != nil {
		return "", formsvc.Body{}, err
	}
	body, err := checked(formsvc.Body{Sections: []formsvc.Section{{ID: "s1", Questions: qs}}})
	return title, body, err
}

func (m module) addQuestions() *tool.Tool {
	return &tool.Tool{
		Name:        "add_questions",
		Areas:       tool.Areas{tool.AreaFiles: tool.Whole},
		Title:       "Add questions",
		Kind:        tool.Action,
		Description: "Add questions at the end of a form. " + kindsLine,
		Params:      `{"type":"object","properties":{"form":{"type":"string"},` + questionsParam + `},"required":["form","questions"]}`,
		Access:      formAccess, Needs: m.formsOn, Timeout: 30 * time.Second, MaxResult: 1000,
		Label: func(a tool.Args) string { return "Adding questions to " + a.Str("form") },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			f, qs, _, err := m.planQuestions(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			fields := []tool.ActionField{{Label: "Form", Value: f.Title}, {Label: "Add " + tool.Count(len(qs), "question"), Value: questionLines(qs)}}
			if f.Answers > 0 {
				fields = append(fields, tool.ActionField{Label: "Responses so far", Value: strconv.FormatInt(f.Answers, 10) + ", kept; they leave these empty"})
			}
			return tool.Proposal{Summary: "Add " + tool.Count(len(qs), "question") + " to " + f.Title, Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			f, qs, body, err := m.planQuestions(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			saved, err := m.Forms.Save(ctx, actor(c.Person), f.ID, f.Version, f.Title, f.Description, body)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: fmt.Sprintf("Done: added %s to form %d, %s.", tool.Count(len(qs), "question"), saved.ID, saved.Title),
				Note: tool.Count(len(qs), "question"), Link: formLink(saved.ID)}, nil
		},
	}
}

// planQuestions checks add_questions: the form as the person may change
// it, the new questions, and its body with them added to its last
// section, checked as Forms checks a save. The form's version is
// recorded at the first proposal, so a form someone saved meanwhile is
// refused rather than saved over.
func (m module) planQuestions(ctx context.Context, c *tool.Call) (formsvc.Form, []formsvc.Question, formsvc.Body, error) {
	f, err := m.form(ctx, c)
	if err != nil {
		return f, nil, formsvc.Body{}, err
	}
	if seen := c.Args.Num("version"); seen != 0 && int32(seen) != f.Version {
		return f, nil, formsvc.Body{}, tool.Refuse(f.Title + " was changed after this was proposed; read it again")
	}
	c.Args["version"] = float64(f.Version)
	qs, err := questions(c, f.Body)
	if err != nil {
		return f, nil, formsvc.Body{}, err
	}
	body := f.Body
	body.Sections = append([]formsvc.Section(nil), body.Sections...)
	last := &body.Sections[len(body.Sections)-1]
	last.Questions = append(append([]formsvc.Question(nil), last.Questions...), qs...)
	body, err = checked(body)
	return f, qs, body, err
}
