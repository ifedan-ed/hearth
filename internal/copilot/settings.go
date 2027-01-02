package copilot

import (
	"context"
	"errors"
	"hearth/internal/orgpolicy"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"hearth/internal/copilot/tool"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/llm"
	"hearth/internal/notes"
)

// Instance in a person's model choice means "the admins' model".
const Instance = "instance"

// CopilotAdmin is the admins' settings, shared with the Office editor's
// assistant.
type CopilotAdmin struct {
	// Enabled: the Copilot for everyone but guests.
	Enabled bool `json:"enabled"`
	// Office: the assistant inside the Office editor.
	Office bool `json:"office"`
	// Model is the default chat model (a LiteLLM model with mode chat);
	// the Office assistant always uses it.
	Model string `json:"model" minLength:"1" maxLength:"200"`
}

// CopilotAdminView is the admin screen's data.
type CopilotAdminView struct {
	CopilotAdmin
	// Limits are the deployment's limits: calls per person per day, by
	// tool name. A tool not named has none (the start: no limits).
	Limits map[string]int `json:"limits" readOnly:"true"`
	// Tools are every tool there is, for the limits' list.
	Tools []ToolInfo `json:"tools" readOnly:"true"`
	// WebSearch is the LiteLLM search tool the Copilot searches the web
	// with ("": web search is off). Set with its own request.
	WebSearch string `json:"webSearch" readOnly:"true"`
	// SearchTools are the search tools LiteLLM offers (empty when it
	// has none or cannot be asked).
	SearchTools []string `json:"searchTools" readOnly:"true"`
	// ImageModel is the LiteLLM image model the Copilot makes and edits
	// pictures with ("": off, the image tools are not offered). Set with
	// its own request.
	ImageModel string `json:"imageModel" readOnly:"true"`
	// ImageModels are LiteLLM's models whose mode is image_generation
	// (empty when it has none or cannot be asked).
	ImageModels []string `json:"imageModels" readOnly:"true"`
	// PeopleModels and PeopleImageModels are what people may choose in
	// Settings, Copilot besides the defaults (which they always may).
	// Set with their own request.
	PeopleModels      []string `json:"peopleModels" readOnly:"true"`
	PeopleImageModels []string `json:"peopleImageModels" readOnly:"true"`
	// Possible: a model proxy is set up on this server.
	Possible bool `json:"possible" readOnly:"true"`
	// Models are the chat models LiteLLM offers (empty when it cannot be
	// asked; Error says why).
	Models []string `json:"models" readOnly:"true"`
	Error  string   `json:"error,omitempty" readOnly:"true"`
}

// ToolInfo is a tool as the admins' screen lists it.
type ToolInfo struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	// Group is its module ("files", "mail").
	Group string `json:"group"`
	Kind  string `json:"kind" enum:"read,action"`
}

// CopilotSettings is a person's Copilot settings, with the choices the
// admins allow.
type CopilotSettings struct {
	// Available: the Copilot is set up and on for them.
	Available bool `json:"available"`
	// Model is their choice: "instance" (the admins') or a model name.
	Model string `json:"model"`
	// DefaultModel is the admins' model; Models are the others they may
	// choose.
	DefaultModel string   `json:"defaultModel"`
	Models       []string `json:"models"`
	// MakePictures: the image model makes pictures in their chats unless
	// a chat's composer says otherwise (off by default: the Copilot draws
	// SVG figures, which are more accurate). ImageModel is the one it
	// makes them with: "instance" (the admins' default) or an image
	// model; DefaultImageModel is the admins' ("": the image tools are off
	// for everyone, and neither is shown), ImageModels the others they may
	// choose.
	MakePictures      bool     `json:"makePictures"`
	ImageModel        string   `json:"imageModel"`
	DefaultImageModel string   `json:"defaultImageModel"`
	ImageModels       []string `json:"imageModels"`
	// WebSearch: the web tools are offered to them; WebSearchPossible:
	// the admins set a search tool.
	WebSearch         bool `json:"webSearch"`
	WebSearchPossible bool `json:"webSearchPossible"`
	// VoiceModel and Voice read answers aloud: VoiceReader ("reader"),
	// their Reader voice, or a speech model and one of its voices.
	VoiceModel string `json:"voiceModel"`
	Voice      string `json:"voice"`
	// Steps is how chats show the activity above an answer (its
	// thoughts and tool steps): StepsCollapsed, one line that opens into
	// the list; StepsExpanded, the list; StepsHidden, the answer alone
	// (the steps behind the answer's menu).
	Steps string `json:"steps" enum:"collapsed,expanded,hidden"`
	// Instructions are theirs for every chat; Memory is what the Copilot
	// keeps about them (update_memory), shown and edited here; MemoryOn
	// switches its use and its keeping (context.go).
	Instructions string `json:"instructions"`
	Memory       string `json:"memory"`
	MemoryOn     bool   `json:"memoryOn"`
	// DraftReplies: the Copilot drafts a reply to each new message that
	// needs one, into Drafts, never sending (drafts.go).
	DraftReplies bool `json:"draftReplies"`
	Access
}

// The choices for CopilotSettings.Steps, as stored (user_copilot.steps).
const (
	StepsCollapsed = "collapsed"
	StepsExpanded  = "expanded"
	StepsHidden    = "hidden"
)

// Access is what of the person's own the Copilot may reach (each on
// until they switch it off): mail, files (with PDFs and saving
// answers), the calendar (with contacts and tasks) and notes.
type Access struct {
	Mail     bool `json:"mail"`
	Files    bool `json:"files"`
	Calendar bool `json:"calendar"`
	Notes    bool `json:"notes"`
}

// CopilotChange is a change to a person's settings: only the fields
// given change.
type CopilotChange struct {
	Model        *string `json:"model,omitempty" maxLength:"200"`
	MakePictures *bool   `json:"makePictures,omitempty"`
	ImageModel   *string `json:"imageModel,omitempty" maxLength:"200"`
	WebSearch    *bool   `json:"webSearch,omitempty"`
	// VoiceModel and Voice change together.
	VoiceModel   *string `json:"voiceModel,omitempty" maxLength:"200"`
	Voice        *string `json:"voice,omitempty" maxLength:"64"`
	Steps        *string `json:"steps,omitempty" enum:"collapsed,expanded,hidden"`
	DraftReplies *bool   `json:"draftReplies,omitempty"`
	// Instructions and Memory are the whole new texts (at most
	// MaxContextText characters each); "" empties one.
	Instructions *string `json:"instructions,omitempty" maxLength:"4000"`
	Memory       *string `json:"memory,omitempty" maxLength:"4000"`
	MemoryOn     *bool   `json:"memoryOn,omitempty"`
	Mail         *bool   `json:"mail,omitempty"`
	Files        *bool   `json:"files,omitempty"`
	Calendar     *bool   `json:"calendar,omitempty"`
	Notes        *bool   `json:"notes,omitempty"`
}

// VoiceReader in a person's voice model means "my Reader voice".
const VoiceReader = "reader"

// settings reads the one row, putting it back if it went (the migration
// writes it; tests empty tables).
func (s *Service) settings(ctx context.Context) (store.GetAISettingsRow, error) {
	row, err := s.q.GetAISettings(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := s.q.EnsureAISettings(ctx); err != nil {
			return row, err
		}
		row, err = s.q.GetAISettings(ctx)
	}
	return row, err
}

// Available says whether the Copilot is set up and switched on (the app
// menu lists it only then).
func (s *Service) Available(ctx context.Context) (bool, error) {
	if !s.llm.Enabled() {
		return false, nil
	}
	row, err := s.settings(ctx)
	return s.on(ctx, row.CopilotEnabled), err
}

// on is the admins' switch, unless the server's settings say off
// (APPS_OFF).
func (s *Service) on(ctx context.Context, enabled bool) bool {
	return enabled && (s.apps == nil || !s.apps.Off(ctx, "copilot"))
}

// AppOn and SetAppOn are the Copilot's switch as Administration, Apps
// works it (appswitch.Switch): the same setting as the Copilot's own page.
func (s *Service) AppOn(ctx context.Context) (ready, on bool, err error) {
	if !s.llm.Enabled() {
		return false, false, nil
	}
	row, err := s.settings(ctx)
	return true, row.CopilotEnabled, err
}

// SetAppOn switches the Copilot on or off and changes nothing else.
func (s *Service) SetAppOn(ctx context.Context, on bool) error {
	if _, err := s.settings(ctx); err != nil {
		return err
	}
	return s.q.SetCopilotEnabled(ctx, on)
}

// OfficeAssistant is the Office editor's switch and the shared model
// (office.AssistantSettings).
func (s *Service) OfficeAssistant(ctx context.Context) (bool, string, error) {
	row, err := s.settings(ctx)
	return row.OfficeEnabled, row.Model, err
}

// Models are the chat models LiteLLM offers.
func (s *Service) Models(ctx context.Context) ([]string, error) {
	if !s.llm.Enabled() {
		return nil, ErrOff
	}
	m, err := s.llm.Models(ctx, llm.ModeChat)
	if err != nil {
		s.log.WarnContext(ctx, "copilot: chat models", "err", err)
		return nil, errModels
	}
	return m, nil
}

// AdminSettings is the admins' screen.
func (s *Service) AdminSettings(ctx context.Context) (CopilotAdminView, error) {
	row, err := s.settings(ctx)
	if err != nil {
		return CopilotAdminView{}, err
	}
	limits, err := limitsOf(row.ToolLimits)
	if err != nil {
		return CopilotAdminView{}, err
	}
	v := CopilotAdminView{CopilotAdmin: CopilotAdmin{Enabled: row.CopilotEnabled, Office: row.OfficeEnabled, Model: row.Model},
		Limits: limits, Tools: s.toolList(), WebSearch: row.WebSearch, ImageModel: row.ImageModel,
		PeopleModels: row.PeopleModels, PeopleImageModels: row.PeopleImageModels,
		Possible: s.llm.Enabled(), Models: []string{}, SearchTools: []string{}, ImageModels: []string{}}
	if v.Possible {
		if m, err := s.Models(ctx); err != nil {
			v.Error = err.Error()
			if f, ok := fault.As(err); ok {
				v.Error = f.Message
			}
		} else {
			v.Models = m
		}
		if t, err := s.llm.SearchTools(ctx); err != nil {
			s.log.WarnContext(ctx, "copilot: search tools", "err", err)
		} else {
			v.SearchTools = t
		}
		if m, err := s.llm.Models(ctx, llm.ModeImage); err == nil {
			v.ImageModels = m
		}
	}
	return v, nil
}

// SetAdmin changes the admins' settings; the model must be one LiteLLM
// offers for chat.
func (s *Service) SetAdmin(ctx context.Context, a CopilotAdmin) (CopilotAdminView, error) {
	a.Model = strings.TrimSpace(a.Model)
	models, err := s.Models(ctx)
	if err != nil {
		return CopilotAdminView{}, err
	}
	if !slices.Contains(models, a.Model) {
		return CopilotAdminView{}, errModel
	}
	// The row is there to change (settings puts it back if it went).
	if _, err := s.settings(ctx); err != nil {
		return CopilotAdminView{}, err
	}
	if err := s.q.SetAISettings(ctx, store.SetAISettingsParams{CopilotEnabled: a.Enabled, OfficeEnabled: a.Office, Model: a.Model}); err != nil {
		return CopilotAdminView{}, err
	}
	return s.AdminSettings(ctx)
}

// SetWebSearch chooses the LiteLLM search tool the Copilot searches the
// web with ("": web search off); it must be one LiteLLM offers now.
func (s *Service) SetWebSearch(ctx context.Context, name string) (CopilotAdminView, error) {
	if name = strings.TrimSpace(name); name != "" {
		if !s.llm.Enabled() {
			return CopilotAdminView{}, ErrOff
		}
		tools, err := s.llm.SearchTools(ctx)
		if err != nil {
			s.log.WarnContext(ctx, "copilot: search tools", "err", err)
			return CopilotAdminView{}, errModels
		}
		if !slices.Contains(tools, name) {
			return CopilotAdminView{}, errSearchTool
		}
	}
	if _, err := s.settings(ctx); err != nil {
		return CopilotAdminView{}, err
	}
	if err := s.q.SetCopilotWebSearch(ctx, name); err != nil {
		return CopilotAdminView{}, err
	}
	return s.AdminSettings(ctx)
}

// SetImageModel chooses the image model the Copilot makes and edits
// pictures with ("": off); it must be one LiteLLM offers now whose mode
// is image_generation: a chat model is refused, as is a guess.
func (s *Service) SetImageModel(ctx context.Context, model string) (CopilotAdminView, error) {
	if model = strings.TrimSpace(model); model != "" {
		if !s.llm.Enabled() {
			return CopilotAdminView{}, ErrOff
		}
		models, err := s.llm.Models(ctx, llm.ModeImage)
		if err != nil {
			s.log.WarnContext(ctx, "copilot: image models", "err", err)
			return CopilotAdminView{}, errModels
		}
		if !slices.Contains(models, model) {
			return CopilotAdminView{}, errImageModel
		}
	}
	if _, err := s.settings(ctx); err != nil {
		return CopilotAdminView{}, err
	}
	if err := s.q.SetCopilotImageModel(ctx, model); err != nil {
		return CopilotAdminView{}, err
	}
	return s.AdminSettings(ctx)
}

// SetPeopleModels sets what people may choose besides the defaults:
// chat models and image models, each one LiteLLM offers now in its mode.
func (s *Service) SetPeopleModels(ctx context.Context, models, imageModels []string) (CopilotAdminView, error) {
	if !s.llm.Enabled() {
		return CopilotAdminView{}, ErrOff
	}
	clean := func(names []string, mode string, bad error) ([]string, error) {
		out := []string{}
		if len(names) == 0 {
			return out, nil
		}
		offered, err := s.llm.Models(ctx, mode)
		if err != nil {
			s.log.WarnContext(ctx, "copilot: models", "mode", mode, "err", err)
			return nil, errModels
		}
		for _, n := range names {
			n = strings.TrimSpace(n)
			if !slices.Contains(offered, n) {
				return nil, bad
			}
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
		slices.Sort(out)
		return out, nil
	}
	chat, err := clean(models, llm.ModeChat, errModel)
	if err != nil {
		return CopilotAdminView{}, err
	}
	img, err := clean(imageModels, llm.ModeImage, errImageModel)
	if err != nil {
		return CopilotAdminView{}, err
	}
	if _, err := s.settings(ctx); err != nil {
		return CopilotAdminView{}, err
	}
	if err := s.q.SetCopilotPeopleModels(ctx, store.SetCopilotPeopleModelsParams{Models: chat, ImageModels: img}); err != nil {
		return CopilotAdminView{}, err
	}
	return s.AdminSettings(ctx)
}

// ModelList are the chat models a person may choose (the admins' default
// and the ones they allow) as LiteLLM offers them, with what the screens
// show of them (whether they see pictures, how much they read).
func (s *Service) ModelList(ctx context.Context) ([]llm.ModelInfo, error) {
	if !s.llm.Enabled() {
		return nil, ErrOff
	}
	row, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.llm.Infos(ctx, llm.ModeChat)
	if err != nil {
		s.log.WarnContext(ctx, "copilot: chat models", "err", err)
		return nil, errModels
	}
	return slices.DeleteFunc(m, func(mi llm.ModelInfo) bool { return !allowedModel(row.Model, row.PeopleModels, mi.Name) }), nil
}

// allowedModel says whether a person may use a model: the default, or
// one of the admins' list.
func allowedModel(def string, people []string, name string) bool {
	return name != "" && (name == def || slices.Contains(people, name))
}

// For is a person's settings.
func (s *Service) For(ctx context.Context, userID int64) (CopilotSettings, error) {
	row, err := s.settings(ctx)
	if err != nil {
		return CopilotSettings{}, err
	}
	u, err := s.personal(ctx, userID)
	if err != nil {
		return CopilotSettings{}, err
	}
	// What the organisation's AI policy leaves (O8): Settings offers no
	// more than a turn would take.
	eff, err := orgpolicy.For(ctx, s.q, userID)
	if err != nil {
		return CopilotSettings{}, err
	}
	pol := eff.AI
	models := slices.DeleteFunc(others(row.PeopleModels, row.Model), func(m string) bool { return !pol.Allows(m) })
	if u.Model != Instance && !pol.Allows(u.Model) {
		u.Model = Instance // a choice the policy takes away reads as the default
	}
	return CopilotSettings{Available: s.llm.Enabled() && row.CopilotEnabled && !pol.CopilotOff, Model: u.Model, DefaultModel: row.Model,
		Models: models, MakePictures: u.MakePictures, ImageModel: u.ImageModel, DefaultImageModel: row.ImageModel,
		ImageModels: others(row.PeopleImageModels, row.ImageModel), WebSearch: u.WebSearch, WebSearchPossible: row.WebSearch != "" && !pol.NoWebSearch,
		VoiceModel: u.VoiceModel, Voice: u.Voice, Steps: u.Steps, Instructions: u.Instructions, Memory: u.Memory, MemoryOn: u.MemoryOn,
		DraftReplies: u.DraftReplies,
		Access:       Access{Mail: u.UseMail, Files: u.UseFiles, Calendar: u.UseCalendar, Notes: u.UseNotes}}, nil
}

// others is an allowed list without the default (which the screens show
// as "Default").
func others(list []string, def string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(m string) bool { return m == def })
}

// personal is a person's row, the table's defaults when they have none.
func (s *Service) personal(ctx context.Context, userID int64) (store.UserCopilot, error) {
	u, err := s.q.GetUserCopilot(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.UserCopilot{UserID: userID, Model: Instance, MakePictures: false, ImageModel: Instance, WebSearch: true, VoiceModel: VoiceReader,
			Steps: StepsCollapsed, UseMail: true, UseFiles: true, UseCalendar: true, UseNotes: true, MemoryOn: true}, nil
	}
	return u, err
}

// SetPersonal changes a person's settings, each within what the admins
// allow: a chat model they list (or "instance"), an image model they
// list ("instance", or "" for off), a voice the speech model reads in
// (VoiceReader for the Reader's).
func (s *Service) SetPersonal(ctx context.Context, userID int64, c CopilotChange) (CopilotSettings, error) {
	row, err := s.settings(ctx)
	if err != nil {
		return CopilotSettings{}, err
	}
	if c.Model != nil && *c.Model != Instance && !allowedModel(row.Model, row.PeopleModels, *c.Model) {
		return CopilotSettings{}, errModel
	}
	if c.ImageModel != nil && *c.ImageModel != Instance && !allowedModel(row.ImageModel, row.PeopleImageModels, *c.ImageModel) {
		return CopilotSettings{}, errImageModel
	}
	if (c.VoiceModel == nil) != (c.Voice == nil) {
		return CopilotSettings{}, errVoicePair
	}
	if c.VoiceModel != nil && *c.VoiceModel != VoiceReader {
		if s.checkVoice == nil {
			return CopilotSettings{}, errVoicePair
		}
		if err := s.checkVoice(ctx, *c.VoiceModel, *c.Voice); err != nil {
			return CopilotSettings{}, err
		}
	}
	// The row is read and written with nothing between: a memory saved, or
	// another setting changed, at the same moment stays.
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		u, err := q.LockUserCopilot(ctx, userID)
		if err != nil {
			return err
		}
		c.apply(&u)
		return q.PutUserCopilot(ctx, store.PutUserCopilotParams{UserID: userID, Model: u.Model, MakePictures: u.MakePictures, ImageModel: u.ImageModel,
			WebSearch: u.WebSearch, VoiceModel: u.VoiceModel, Voice: u.Voice, UseMail: u.UseMail, UseFiles: u.UseFiles,
			UseCalendar: u.UseCalendar, UseNotes: u.UseNotes, Steps: u.Steps, Instructions: u.Instructions, Memory: u.Memory, MemoryOn: u.MemoryOn,
			DraftReplies: u.DraftReplies})
	})
	if err != nil {
		return CopilotSettings{}, err
	}
	return s.For(ctx, userID)
}

// apply writes the settings sent into the person's row.
func (c CopilotChange) apply(u *store.UserCopilot) {
	if c.Model != nil {
		u.Model = *c.Model
	}
	if c.ImageModel != nil {
		u.ImageModel = *c.ImageModel
	}
	if c.VoiceModel != nil {
		u.VoiceModel, u.Voice = *c.VoiceModel, *c.Voice
		if u.VoiceModel == VoiceReader {
			u.Voice = ""
		}
	}
	if c.Steps != nil {
		// The API's enum refuses other words before this; the table's
		// check is the last guard.
		u.Steps = *c.Steps
	}
	if c.Instructions != nil {
		u.Instructions = strings.TrimSpace(*c.Instructions)
	}
	if c.Memory != nil {
		u.Memory = strings.TrimSpace(*c.Memory)
	}
	for _, f := range []struct {
		in  *bool
		out *bool
	}{{c.MemoryOn, &u.MemoryOn}, {c.DraftReplies, &u.DraftReplies}, {c.MakePictures, &u.MakePictures}, {c.WebSearch, &u.WebSearch}, {c.Mail, &u.UseMail}, {c.Files, &u.UseFiles}, {c.Calendar, &u.UseCalendar}, {c.Notes, &u.UseNotes}} {
		if f.in != nil {
			*f.out = *f.in
		}
	}
}

// Voice is how a person's answers are read aloud: model "" for their
// Reader voice (reader.SpeakIn's own), else a speech model and voice.
func (s *Service) Voice(ctx context.Context, userID int64) (model, voice string, err error) {
	u, err := s.personal(ctx, userID)
	if err != nil || u.VoiceModel == VoiceReader {
		return "", "", err
	}
	return u.VoiceModel, u.Voice, nil
}

// turnConfig is what a person's turn runs with.
type turnConfig struct {
	// policy is the organisation's AI policy the turn runs under (O8).
	policy orgpolicy.AI
	// model is the person's (or the admins') model.
	model string
	// lim applies the deployment's limits (nil: none).
	lim tool.Limiter
	// sentIn: a send with this key went to that chat already (0: none).
	sentIn int64
	// tools are the settings tools read (tool.Setting), by name: the web
	// search tool ("web_search"), and the modules the person keeps the
	// Copilot out of (tool.Off).
	tools map[string]string
	// models are the chat models the person may ask for a question
	// (the default and the admins' list).
	models []string
	// pictureModel is the image model pictures are made with when they
	// are on ("": the admins have none); tools[SettingImageModel] holds
	// it only while pictures are on (the person's default, or the
	// chat's, Pictures).
	pictureModel string
	// person is what the turn tells the model of the person and the
	// chat's project (context.go).
	person personContext
	// draftReplies: the person has the Copilot draft replies to new mail
	// (with mail theirs to use, under the policy).
	draftReplies bool
	// keep is what the turn keeps the Copilot out of in their files,
	// with the chat's attachments let through (keepOut).
	keep keepOut
}

// underPolicy narrows a turn to the organisation's AI policy: off is
// refused; the models are those it allows (the person's choice, else the
// first allowed; none left is off); web search goes when it says so.
func (c *turnConfig) underPolicy(pol orgpolicy.AI) error {
	if pol.CopilotOff {
		return orgpolicy.ErrCopilotOff
	}
	c.models = slices.DeleteFunc(c.models, func(m string) bool { return !pol.Allows(m) })
	if len(c.models) == 0 {
		return orgpolicy.ErrCopilotOff
	}
	if !pol.Allows(c.model) {
		c.model = c.models[0]
	}
	if pol.NoWebSearch && c.tools != nil {
		c.tools[SettingWebSearch] = ""
	}
	return nil
}

// goingOn is the model a run begun earlier goes on with: its own while it
// is still offered, else the person's.
func (c turnConfig) goingOn(model string) string {
	if slices.Contains(c.models, model) {
		return model
	}
	return c.model
}

// Pictures turns the image model's pictures on or off for one turn (a
// chat's composer); nil keeps the person's default.
func (c *turnConfig) Pictures(on *bool) {
	if on != nil {
		c.tools[SettingImageModel] = ""
		if *on {
			c.tools[SettingImageModel] = c.pictureModel
		}
	}
}

// turn starts a turn of p's in a chat with what these settings decide:
// the one place a turn is made, so the switches (keep) and the rest can
// be left out by none of the ways into the loop (Send, Regenerate,
// Decide, Continue).
func (c turnConfig) turn(p Person, chatID int64) turn {
	return turn{made: true, p: p, chatID: chatID, lim: c.lim, settings: c.tools, keep: c.keep, person: c.person}
}

// errTurnUnmade: a turn reached the loop without its settings
// (turnConfig.turn), a fault in the code, never the person's.
var errTurnUnmade = errors.New("copilot: a turn made without its settings (turnConfig.turn)")

// keepOut is what a turn keeps the Copilot out of in the person's
// files: the Notes area, the Files area, or both, as their switches and
// their organisation's policy say (turnSettings). Its zero value keeps
// out nothing.
type keepOut struct {
	notes, files bool
	// attached are, with Files off, where the files attached to the
	// chat's questions lie (files.Place): the one part of Files the
	// person handed over themselves, in this chat (Attach), so the book
	// tools and the rest still read what was attached here. Files
	// attached in another chat, or uploaded to the Copilot long ago, are
	// not: Files off is the whole of their files but these.
	attached map[files.Place]bool
}

// keepOutOf is a turn's keepOut from its settings, before any file is
// let through.
func keepOutOf(settings map[string]string) keepOut {
	return keepOut{notes: settings[tool.PersonOff(tool.AreaNotes)] != "", files: settings[tool.PersonOff(tool.AreaFiles)] != ""}
}

// any says whether anything is kept out.
func (k keepOut) any() bool { return k.notes || k.files }

// let adds the files ids to those read in spite of Files off: the
// chat's attachments. Only while Files is off (otherwise nothing is
// asked), and only those the person can reach (files.Service.PlacesOf);
// one query and the cached mount table.
func (k *keepOut) let(ctx context.Context, fs *files.Service, p Person, ids []int64) error {
	if !k.files || len(ids) == 0 || fs == nil {
		return nil
	}
	places, err := fs.PlacesOf(ctx, p.Files, ids)
	if err != nil {
		return err
	}
	if k.attached == nil {
		k.attached = make(map[files.Place]bool, len(places))
	}
	for _, pl := range places {
		k.attached[pl] = true
	}
	return nil
}

// person is p as one piece of a turn's work reads their files: unable
// to reach what the person, or their organisation's policy, keeps the
// Copilot out of (files.User.Hiding), so no tool and no step of the
// loop has to remember the switches for Files' sake.
//
//   - Notes off: nothing in the Notes area (notes.Holds: the notebooks
//     folder and everything under it, the person's own and those shared
//     with them). A files tool lists their top folder without it and
//     finds, reads and writes nothing in it.
//   - Files off: nothing but the Notes area (the notes tools write pages
//     there) and the files attached to this chat (attached). The top
//     folder itself stays, so what is left can be listed.
//
// The reason given for a hidden entry is the area's name, which the
// runner turns into the refusal that names the switch
// (tool.Runner, files.User.Kept). Each call makes a person with a
// record of their own, so make one per tool call.
//
// With both areas on it is p itself: nothing is added to a turn.
func (k keepOut) person(p Person) Person {
	if !k.any() {
		return p
	}
	home := files.HomeKey(p.ID)
	p.Files = p.Files.Hiding(func(key, inner string) string {
		switch {
		case notes.Holds(key, inner):
			if k.notes {
				return tool.AreaNotes
			}
		case k.files && !(key == home && inner == "") && !k.attached[files.Place{StorageKey: key, Inner: inner}]:
			return tool.AreaFiles
		}
		return ""
	})
	return p
}

// Settings tools read (tool.Setting).
const (
	// SettingWebSearch is the LiteLLM search tool web_search uses.
	SettingWebSearch = "web_search"
	// SettingImageModel is the LiteLLM image model generate_image and
	// edit_image use.
	SettingImageModel = "image_model"
)

// turnSettings are what a person's turn runs with, checking the Copilot
// is on, in one statement (CopilotTurnSettings): the settings row with
// the deployment's limits, the person's own model,
// and whether a send with this key ("": none) was made before. Each is in
// front of the first word, so they are one round trip.
// chatID names the chat the turn is in, and folderID the folder a new
// chat is made in (0: none); they choose the project (context.go).
func (s *Service) turnSettings(ctx context.Context, p Person, key string, chatID, folderID int64) (turnConfig, error) {
	if !s.llm.Enabled() {
		return turnConfig{}, ErrOff
	}
	arg := store.CopilotTurnSettingsParams{SendKey: key, UserID: p.ID, ChatID: chatID, FolderID: folderID}
	row, err := s.q.CopilotTurnSettings(ctx, arg)
	if errors.Is(err, pgx.ErrNoRows) {
		// The migration writes the row; tests empty tables.
		if err := s.q.EnsureAISettings(ctx); err != nil {
			return turnConfig{}, err
		}
		row, err = s.q.CopilotTurnSettings(ctx, arg)
	}
	if err != nil {
		return turnConfig{}, err
	}
	if !s.on(ctx, row.CopilotEnabled) {
		return turnConfig{}, ErrDisabled
	}
	c := turnConfig{model: row.Model, sentIn: row.SentIn, tools: map[string]string{SettingWebSearch: row.WebSearch, SettingImageModel: row.ImageModel},
		models: append([]string{row.Model}, row.PeopleModels...), draftReplies: row.DraftReplies,
		person: personContext{instructions: row.PersonalInstructions, memoryOn: row.MemoryOn, memory: row.Memory,
			project: row.ProjectNames, projectRules: row.ProjectInstructions, projectFiles: projectFilesOf(row.ProjectFiles)}}
	if s.apps != nil {
		// The tools of apps this server has switched off.
		for _, name := range s.apps.Tools(ctx) {
			c.tools[tool.OffTool(name)] = "off"
		}
	}
	if !c.person.memoryOn {
		// Memory off: neither told nor kept (update_memory not offered).
		c.tools[tool.Off("memory")] = "off"
	}
	// The person's choices, each within what the admins allow now: a
	// choice the admins have since taken off their list is the default
	// again.
	if allowedModel(row.Model, row.PeopleModels, row.PersonalModel) {
		c.model = row.PersonalModel
	}
	// Pictures: the admins' default image model ("" leaves the image
	// tools off for everyone), or the person's if the admins allow it;
	// offered only while pictures are on.
	c.pictureModel = row.ImageModel
	if im := row.PersonalImageModel; row.ImageModel != "" && allowedModel(row.ImageModel, row.PeopleImageModels, im) {
		c.pictureModel = im
	}
	c.tools[SettingImageModel] = ""
	c.Pictures(&row.PersonalMakePictures)
	if !row.PersonalWebSearch {
		c.tools[SettingWebSearch] = ""
	}
	// The organisation's AI policy (O8), read in the same statement: it
	// narrows what the admins and the person chose, never widens it.
	pmodels, err := orgpolicy.ModelsFromJSON(row.PolicyModels)
	if err != nil {
		return turnConfig{}, err
	}
	pol := orgpolicy.AI{CopilotOff: row.PolicyOff, Models: pmodels, NoWebSearch: row.PolicyNoWeb, OffAreas: row.PolicyAreas}
	c.policy = pol
	if err := c.underPolicy(pol); err != nil {
		return turnConfig{}, err
	}
	use := map[string]bool{"mail": row.UseMail, "files": row.UseFiles, "calendar": row.UseCalendar, "notes": row.UseNotes}
	for _, area := range pol.OffAreas {
		use[area] = false
	}
	// Drafted replies read the person's mail: only while mail is theirs
	// to use, under the policy too.
	c.draftReplies = c.draftReplies && use["mail"]
	// One setting per area switched off: what the registry (tools that
	// are nothing without the area), the tools partly about it and the
	// person's identity for Files (keepOut) all read.
	for area, on := range use {
		if !on {
			c.tools[tool.PersonOff(area)] = "off"
		}
	}
	// With every area off the index's search is withdrawn too: a person
	// who switched everything off expects no search of their things; the
	// spaces keep their own search (search_spaces).
	if !use["mail"] && !use["files"] && !use["calendar"] && !use["notes"] {
		c.tools[tool.Off("index")] = "off"
	}
	c.keep = keepOutOf(c.tools)
	if c.keep.files && chatID != 0 {
		ids, err := s.q.CopilotChatFiles(ctx, store.CopilotChatFilesParams{ChatID: chatID, UserID: p.ID})
		if err != nil {
			return turnConfig{}, err
		}
		if err := c.keep.let(ctx, s.files, p, ids); err != nil {
			return turnConfig{}, err
		}
	}
	if err := s.keptProjectFiles(ctx, p, &c); err != nil {
		return turnConfig{}, err
	}
	limits, err := limitsOf(row.ToolLimits)
	if err != nil {
		return turnConfig{}, err
	}
	c.lim = s.limiter(limits)
	return c, nil
}

// OfferedModels are the chat models the admins offer (the default first):
// what an AI policy may narrow (Administration, Security).
func (s *Service) OfferedModels(ctx context.Context) ([]string, error) {
	row, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, m := range append([]string{row.Model}, row.PeopleModels...) {
		if m != "" && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out, nil
}

// keptProjectFiles takes out of a turn's instructions the project's
// files the person keeps the Copilot out of: their names and paths are
// written into every turn of the project's chats (context.go), which
// with Files or Notes off would tell the model of what it may not read.
// Asked of Files as the narrowed person (keepOut), so the rule is the
// one the tools run under; one query, and only for a person with a
// switch off whose chat is in a project with files.
func (s *Service) keptProjectFiles(ctx context.Context, p Person, c *turnConfig) error {
	if len(c.person.projectFiles) == 0 || !c.keep.any() {
		return nil
	}
	if s.files == nil {
		c.person.projectFiles = nil
		return nil
	}
	ids := make([]int64, len(c.person.projectFiles))
	for i, f := range c.person.projectFiles {
		ids[i] = f.ID
	}
	nodes, err := s.files.ByIDs(ctx, c.keep.person(p).Files, ids)
	if err != nil {
		return err
	}
	seen := make(map[int64]bool, len(nodes))
	for _, n := range nodes {
		seen[n.ID] = true
	}
	c.person.projectFiles = slices.DeleteFunc(c.person.projectFiles, func(f ProjectFile) bool { return !seen[f.ID] })
	return nil
}
