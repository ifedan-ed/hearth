package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"hearth/internal/copilot"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/htmlpage"
	"hearth/internal/llm"
	"hearth/internal/pim"
	"hearth/internal/spaces"
	"hearth/internal/users"
)

// The Copilot's API (internal/copilot): settings, chats, and the two
// requests that run a turn (a new message, a decision on a proposed
// action), whose answers stream as server-sent events. Every operation is
// Member: guests have no Copilot.

// cuser is the signed-in person as the Copilot sees them: the same
// identities the files, calendar, mail and spaces APIs build, so its tools
// have exactly the person's rights.
func cuser(p *Principal) copilot.Person {
	u := p.User
	pu := pim.UserOf(u)
	name := u.DisplayName
	if name == "" {
		name = u.Username
	}
	return copilot.Person{ID: u.ID, Username: u.Username, Name: name, Zone: pu.Zone, Files: fuser(p), PIM: pu, Mail: muser(p),
		Spaces: spaces.Actor{ID: u.ID, Name: name, Guest: u.Kind == users.KindGuest}}
}

type copilotPersonalOutput struct{ Body copilot.CopilotSettings }

// copilotPersonalInput changes a person's settings: only the fields sent.
type copilotPersonalInput struct {
	Body copilot.CopilotChange
}

// copilotPeopleModelsInput lists what people may choose besides the
// defaults.
type copilotPeopleModelsInput struct {
	Body struct {
		Models      []string `json:"models" maxItems:"200" doc:"Chat models people may choose"`
		ImageModels []string `json:"imageModels" maxItems:"200" doc:"Image models people may choose"`
	}
}

// copilotSpeechInput is a piece of an answer to read aloud.
type copilotSpeechInput struct {
	Body struct {
		Text string `json:"text" minLength:"1" maxLength:"8000" doc:"A sentence or paragraph of an answer, at most 2000 characters"`
	}
}

type copilotAdminOutput struct{ Body copilot.CopilotAdminView }

type copilotAdminInput struct{ Body copilot.CopilotAdmin }

type copilotLimitsInput struct {
	Body struct {
		Limits map[string]int `json:"limits" doc:"Calls per person per day, by tool name; a tool left out has no limit"`
	}
}

// copilotWebSearchInput names the search tool ("": off).
type copilotWebSearchInput struct {
	Body struct {
		Tool string `json:"tool" maxLength:"200"`
	}
}

// copilotImageModelInput names the image model ("": off).
type copilotImageModelInput struct {
	Body struct {
		Model string `json:"model" maxLength:"200" doc:"A LiteLLM model whose mode is image_generation; empty: the image tools are off"`
	}
}

// copilotPageInput names a page the Copilot made, by its key.
type copilotPageInput struct {
	Key string `path:"key" minLength:"10" maxLength:"64" pattern:"^[A-Za-z0-9_-]+$"`
	// Download asks for it as a file to save, under its title.
	Download bool `query:"download" doc:"Sent as a download, named after the page"`
	// Alone asks for the page to fill a tab of its own (htmlpage.Alone).
	Alone bool `query:"alone" doc:"A document that frames the page, for a tab of its own"`
}

// copilotPictureInput names a picture the Copilot made, by its key.
type copilotPictureInput struct {
	Key   string `path:"key" minLength:"10" maxLength:"64" pattern:"^[A-Za-z0-9_-]+$"`
	Theme string `query:"theme" enum:"light,dark," doc:"A figure's version for dark pages (dark) or light ones (the default)"`
	// Download asks for it as a file to save, under its title.
	Download bool `query:"download" doc:"Sent as a download, named after the picture"`
}

// copilotPicturePath names a picture of a chat by its key.
type copilotPicturePath struct {
	Key string `path:"key" minLength:"10" maxLength:"64" pattern:"^[A-Za-z0-9_-]+$"`
}

// pptxType is a .pptx's media type.
const pptxType = "application/vnd.openxmlformats-officedocument.presentationml.presentation"

type copilotPresentationInput struct {
	Key string `path:"key" minLength:"10" maxLength:"64" pattern:"^[A-Za-z0-9_-]+$"`
}

type copilotPresentationOutput struct{ Body copilot.PresentationView }

// docxType is a .docx's media type.
const docxType = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"

type copilotReportOutput struct{ Body copilot.ReportView }

type copilotInfographicOutput struct{ Body copilot.InfographicView }

type copilotPresentationSlideInput struct {
	Key string `path:"key" minLength:"10" maxLength:"64" pattern:"^[A-Za-z0-9_-]+$"`
	N   int    `path:"n" minimum:"1" maximum:"40"`
}

type copilotPresentationSaveInput struct {
	Key  string `path:"key" minLength:"10" maxLength:"64" pattern:"^[A-Za-z0-9_-]+$"`
	Body struct {
		Folder string `json:"folder,omitempty" maxLength:"4096" doc:"Where to save it (your Copilot folder when left out)"`
		Name   string `json:"name,omitempty" maxLength:"200" doc:"The file's name (the title when left out)"`
	}
}

type copilotPresentationSaveOutput struct{ Body copilot.SavedPresentation }

type copilotPresentationThemeInput struct {
	Key  string `path:"key" minLength:"10" maxLength:"64" pattern:"^[A-Za-z0-9_-]+$"`
	Body struct {
		Theme string `json:"theme" maxLength:"40" doc:"One of the presentation themes"`
	}
}

type copilotModelsOutput struct {
	Body struct {
		// Models are the chat models' names (kept for the settings
		// screens); Info the same models with what the chat shows of them.
		Models []string        `json:"models"`
		Info   []llm.ModelInfo `json:"info"`
	}
}

type copilotChatsInput struct {
	Q        string `query:"q" maxLength:"200" doc:"Words to find in titles, questions and answers"`
	Folder   string `query:"folder" pattern:"^(none|[0-9]+)?$" doc:"none: only chats in no folder; a folder's id: only its chats; empty: all"`
	Pinned   string `query:"pinned" enum:"true,false," doc:"true: only pinned chats; false: only the others; empty: both"`
	Archived bool   `query:"archived" doc:"The archived chats instead of the others"`
	Before   string `query:"before" maxLength:"60" doc:"The next page: the list's next cursor"`
	Limit    int    `query:"limit" minimum:"1" maximum:"200" default:"50"`
}

type copilotChatsOutput struct{ Body copilot.ChatList }

type copilotChatPath struct {
	ID int64 `path:"id"`
}

// copilotSaveInput saves one turn's answer as a file (Save as).
type copilotSaveInput struct {
	ID   int64 `path:"id"`
	Run  int64 `path:"run"`
	Body copilot.SaveAs
}

// copilotSavedOutput is the saved file: where it is and where it opens.
type copilotSavedOutput struct {
	Body struct {
		ID   int64  `json:"id"`
		Path string `json:"path"`
		Name string `json:"name"`
	}
}

type copilotChatInput struct {
	ID     int64 `path:"id"`
	At     int64 `query:"at" minimum:"0" doc:"Draw the branch through this message (a question or an answer) instead of the one shown"`
	Turns  int   `query:"turns" minimum:"0" maximum:"1000" doc:"How many of the newest turns to draw; 0: the whole branch"`
	Before int64 `query:"before" minimum:"0" doc:"With turns: the turns before this question (scrolling up)"`
}

type copilotChatOutput struct{ Body copilot.Chat }

type copilotChatInfoOutput struct{ Body copilot.ChatInfo }

type copilotPatchInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Title    *string `json:"title,omitempty" minLength:"1" maxLength:"200"`
		Folder   *int64  `json:"folder,omitempty" minimum:"0" doc:"The folder to put it in; 0: out of any folder"`
		Pinned   *bool   `json:"pinned,omitempty"`
		Archived *bool   `json:"archived,omitempty"`
	}
}

type copilotShareInput struct {
	ID   int64 `path:"id"`
	Body struct {
		On bool `json:"on"`
	}
}

type copilotSharedInput struct {
	Token  string `path:"token" maxLength:"64"`
	Turns  int    `query:"turns" minimum:"0" maximum:"1000" doc:"How many of the newest turns to draw; 0: the whole branch"`
	Before int64  `query:"before" minimum:"0" doc:"With turns: the turns before this question (scrolling up)"`
}

type copilotBranchInput struct {
	ID     int64 `path:"id"`
	Turns  int   `query:"turns" minimum:"0" maximum:"1000" doc:"How many of the newest turns to draw; 0: the whole branch"`
	Before int64 `query:"before" minimum:"0" doc:"With turns: the turns before this question (scrolling up)"`
	Body   struct {
		Message int64 `json:"message,omitempty" minimum:"0" doc:"Show the branch through this message: a version of a question, or another answer"`
		Run     int64 `json:"run,omitempty" minimum:"0" doc:"Or through this run: one of a question's answers (not with message)"`
	}
}

type copilotRegenerateInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Message int64  `json:"message" minimum:"1" doc:"The question to answer again"`
		Model   string `json:"model,omitempty" maxLength:"200" doc:"Answer with this model; empty: the person's"`
	}
}

type copilotSendInput struct {
	Body struct {
		// Chat is the chat to continue; 0 starts a new one.
		Chat   int64  `json:"chat" minimum:"0"`
		Folder int64  `json:"folder,omitempty" minimum:"0" doc:"A new chat's folder"`
		Text   string `json:"text" minLength:"1" maxLength:"20000"`
		// Page says what the person has open ("Files: /Projects").
		Page  string `json:"page,omitempty" maxLength:"500"`
		After int64  `json:"after,omitempty" minimum:"0" doc:"The answer (run) this question follows, a branch made on purpose; 0: the end of the branch shown"`
		Edit  int64  `json:"edit,omitempty" minimum:"0" doc:"Send this as a new version of that question instead (not with after)"`
		Seen  int64  `json:"seen,omitempty" minimum:"0" doc:"The last answer (run) the device showed, for the next question: it goes after the newest answer at or below that one (another device may have asked meanwhile; the run event's follows says which). Not with after or edit"`
		Model string `json:"model,omitempty" maxLength:"200" doc:"Answer with this model; empty: the person's"`
		Key   string `json:"key,omitempty" maxLength:"64" doc:"The sender's own key for this send: a retry with it is not answered twice"`
		// Pictures turns the image model's pictures on or off for this
		// question (the chat's composer); absent: the person's default.
		Pictures *bool `json:"pictures,omitempty" doc:"Let the image model make pictures for this question; absent: your setting"`
		// Attachments are draft attachments to send with it.
		Attachments []int64 `json:"attachments,omitempty" maxItems:"10"`
		// Document: asked from beside a document in the Office editor (its
		// AI Tools chat), with the document's text as it is now.
		Document *copilot.Document `json:"document,omitempty"`
		// Open: the file open beside the Copilot's panel (the reader or
		// the PDF workspace), for questions about that book.
		Open *copilotOpenFile `json:"open,omitempty"`
	}
}

// copilotOpenFile is the file open beside the Copilot's panel.
type copilotOpenFile struct {
	File int64  `json:"file" minimum:"1"`
	In   string `json:"in" enum:"reader,pdf" doc:"The app it is open in"`
}

// officeTaskInput is one quick action of the Office editor's AI Tools.
type officeTaskInput struct {
	Body struct {
		Model  string `json:"model,omitempty" maxLength:"200" doc:"Answer with this chat model; empty: the person's"`
		System string `json:"system" maxLength:"8000" doc:"The task's rules"`
		User   string `json:"user" minLength:"1" maxLength:"250000" doc:"The material, inside tags, and the instruction"`
	}
}

type copilotDecideInput struct {
	ID     int64 `path:"id"`
	Action int64 `path:"action"`
	Body   struct {
		Run bool `json:"run" doc:"true: run it; false: decline it"`
	}
}

type copilotContinueInput struct {
	ID  int64 `path:"id"`
	Run int64 `path:"run"`
}

type copilotFoldersOutput struct {
	Body struct {
		Folders []copilot.ChatFolder `json:"folders"`
	}
}

type copilotFolderOutput struct{ Body copilot.ChatFolder }

type copilotFolderCreateInput struct {
	Body struct {
		Name   string `json:"name" minLength:"1" maxLength:"100"`
		Parent int64  `json:"parent,omitempty" minimum:"0" doc:"The folder it goes in; 0: the top"`
	}
}

type copilotFolderPath struct {
	Folder int64 `path:"folder"`
}

// copilotFolderProjectInput is a folder's project: its instructions and
// its files by id (empty both: an ordinary folder again).
type copilotFolderProjectInput struct {
	Folder int64 `path:"folder"`
	Body   struct {
		Instructions string  `json:"instructions" maxLength:"4000"`
		Files        []int64 `json:"files" maxItems:"50"`
	}
}

type copilotFolderChangeInput struct {
	Folder int64 `path:"folder"`
	Body   struct {
		Name     *string `json:"name,omitempty" minLength:"1" maxLength:"100"`
		Parent   *int64  `json:"parent,omitempty" minimum:"0" doc:"Move it into this folder; 0: to the top"`
		Position *int    `json:"position,omitempty" minimum:"0" maximum:"100000"`
	}
}

type copilotAttachInput struct {
	Body struct {
		File int64 `json:"file" minimum:"1" doc:"The file's id in Hearth"`
	}
}

type copilotUploadInput struct {
	Name string `query:"name" minLength:"1" maxLength:"255" doc:"The file's name"`
	streamBody
}

type copilotAttachmentPath struct {
	Attachment int64 `path:"attachment"`
}

type copilotAttachmentPreviewInput struct {
	Attachment  int64  `path:"attachment"`
	W           int    `query:"w" minimum:"16" maximum:"1024" default:"256" doc:"The preview's longest side in pixels"`
	IfNoneMatch string `header:"If-None-Match"`
}

type copilotAttachmentOutput struct{ Body copilot.ChatAttachment }

var errUploadSize = fault.New(413, "too_large", fmt.Sprintf("A file sent to the Copilot is at most %d MB", copilot.MaxUpload>>20))

// capped is an upload's body, refused with tooLarge when it is longer
// than left (whether it said so or not).
type capped struct {
	r        io.Reader
	left     int64
	tooLarge error
}

func (c *capped) Read(p []byte) (int, error) {
	if c.left <= 0 {
		// One byte more than allowed tells a long body from one exactly
		// at the limit.
		var one [1]byte
		if n, _ := c.r.Read(one[:]); n > 0 {
			return 0, c.tooLarge
		}
		return 0, io.EOF
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

// keepAlive is how often an idle turn's stream sends a comment, so
// proxies keep it open while a tool reads a large folder.
const keepAlive = 15 * time.Second

// copilotStream runs a task whose answer is not kept (Office's and
// Talk's quick answers) and streams its events (text/event-stream, one
// JSON event per "data:" line): the device going away ends it, since
// nobody could read it afterwards. A refusal before the first event (the
// Copilot is off) is an ordinary error answer.
func (s *Server) copilotStream(run func(ctx context.Context, emit copilot.Emit) error) *huma.StreamResponse {
	return s.turnStream(false, run)
}

// chatStream runs a chat's turn and streams its events as copilotStream
// does, but the turn does not depend on the device: it runs to its end
// on the server, and is kept, when the device closes the chat, locks
// the phone or loses the network; only Stop ends it early. Events after
// the device left are dropped; another device sees the turn through the
// live event (copilot.EventChat) and reads the chat.
func (s *Server) chatStream(run func(ctx context.Context, emit copilot.Emit) error) *huma.StreamResponse {
	return s.turnStream(true, run)
}

func (s *Server) turnStream(detach bool, run func(ctx context.Context, emit copilot.Emit) error) *huma.StreamResponse {
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		_, w := humago.Unwrap(hctx)
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(time.Time{})
		ctx := hctx.Context()
		runCtx := ctx
		if detach {
			runCtx = context.WithoutCancel(ctx)
		}
		var mu sync.Mutex
		started := false
		write := func(line string) {
			_, _ = fmt.Fprint(hctx.BodyWriter(), line)
			_ = rc.Flush()
		}
		emit := func(e copilot.TurnEvent) {
			mu.Lock()
			defer mu.Unlock()
			if ctx.Err() != nil {
				return // the device has gone; the turn goes on
			}
			if !started {
				started = true
				hctx.SetHeader("Content-Type", "text/event-stream")
				hctx.SetHeader("Cache-Control", "no-store")
				hctx.SetHeader("X-Accel-Buffering", "no")
				hctx.SetStatus(http.StatusOK)
			}
			raw, _ := json.Marshal(e)
			write("data: " + string(raw) + "\n\n")
		}
		// Waited for: nothing may write once the answer has ended.
		stop, ended := make(chan struct{}), make(chan struct{})
		defer func() { close(stop); <-ended }()
		go func() {
			defer close(ended)
			t := time.NewTicker(keepAlive)
			defer t.Stop()
			for {
				select {
				case <-stop:
					return
				case <-ctx.Done():
					return
				case <-t.C:
					mu.Lock()
					if started {
						write(": keepalive\n\n")
					}
					mu.Unlock()
				}
			}
		}()
		err := run(runCtx, emit)
		if err == nil {
			return
		}
		mu.Lock()
		begun := started
		mu.Unlock()
		if !begun {
			s.writeErr(hctx, err)
			return
		}
		// The stream has begun: the error goes in it, as its last event.
		emit(copilot.TurnEvent{Type: "error", Error: toAPI(ctx, s.log, err).(*apiError).Message})
	}}
}

func (s *Server) registerCopilot() {
	tags := []string{"Copilot"}
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Tags: tags, Summary: summary}
	}
	// The events' schema is named in the document, so the web app's
	// types include it.
	event := s.api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[copilot.TurnEvent](), true, "")
	stream := map[string]*huma.Response{"200": {Description: "Server-sent events, one JSON TurnEvent per data line",
		Content: map[string]*huma.MediaType{"text/event-stream": {Schema: event}}}}

	register(s, op("me-copilot", http.MethodGet, "/me/copilot", "Your Copilot settings, and whether it is available"), Member,
		func(ctx context.Context, _ *empty) (*copilotPersonalOutput, error) {
			out, err := s.copilot.For(ctx, principal(ctx).User.ID)
			return &copilotPersonalOutput{Body: out}, err
		})
	register(s, op("me-copilot-set", http.MethodPut, "/me/copilot", "Change your Copilot settings (the fields sent)"), Member,
		func(ctx context.Context, in *copilotPersonalInput) (*copilotPersonalOutput, error) {
			out, err := s.copilot.SetPersonal(ctx, principal(ctx).User.ID, in.Body)
			if err == nil {
				// Files switched on for the Copilot: its folder is
				// made now (OpenFolder looks at the switch itself).
				s.copilot.OpenFolder(ctx, cuser(principal(ctx)))
			}
			return &copilotPersonalOutput{Body: out}, err
		})
	register(s, huma.Operation{OperationID: "copilot-speech", Method: http.MethodPost, Path: "/copilot/speech", Tags: tags,
		Summary:   "A piece of an answer read aloud in your Copilot voice, as audio. Nothing is kept.",
		Responses: map[string]*huma.Response{"200": {Description: "The audio", Content: map[string]*huma.MediaType{"audio/mpeg": {}, "audio/wav": {}}}}}, Member,
		func(ctx context.Context, in *copilotSpeechInput) (*huma.StreamResponse, error) {
			uid := principal(ctx).User.ID
			model, voice, err := s.copilot.Voice(ctx, uid)
			if err != nil {
				return nil, err
			}
			a, err := s.reader.SpeakIn(ctx, uid, model, voice, in.Body.Text)
			if err != nil {
				return nil, err
			}
			return s.audioStream(a), nil
		})
	register(s, op("copilot-models", http.MethodGet, "/copilot/models", "The chat models LiteLLM offers, and which see pictures"), Member,
		func(ctx context.Context, _ *empty) (*copilotModelsOutput, error) {
			m, err := s.copilot.ModelList(ctx)
			out := &copilotModelsOutput{}
			out.Body.Info, out.Body.Models = m, make([]string, len(m))
			for i, mi := range m {
				out.Body.Models[i] = mi.Name
			}
			return out, err
		})
	register(s, op("admin-copilot", http.MethodGet, "/admin/copilot", "The Copilot's and the Office assistant's settings"), Admin,
		func(ctx context.Context, _ *empty) (*copilotAdminOutput, error) {
			out, err := s.copilot.AdminSettings(ctx)
			return &copilotAdminOutput{Body: out}, err
		})
	register(s, op("admin-copilot-set", http.MethodPut, "/admin/copilot", "Change the Copilot's and the Office assistant's settings"), AdminFresh,
		func(ctx context.Context, in *copilotAdminInput) (*copilotAdminOutput, error) {
			out, err := s.copilot.SetAdmin(ctx, in.Body)
			if err == nil {
				s.switches.Changed(ctx)
			}
			return &copilotAdminOutput{Body: out}, err
		})
	register(s, op("admin-copilot-limits", http.MethodPut, "/admin/copilot/limits", "Set this server's limits on the Copilot's tools (none by default)"), AdminFresh,
		func(ctx context.Context, in *copilotLimitsInput) (*copilotAdminOutput, error) {
			out, err := s.copilot.SetLimits(ctx, in.Body.Limits)
			return &copilotAdminOutput{Body: out}, err
		})

	register(s, op("admin-copilot-web-search", http.MethodPut, "/admin/copilot/web-search", "Choose the model proxy's search tool the Copilot searches the web with (none: web search off)"), AdminFresh,
		func(ctx context.Context, in *copilotWebSearchInput) (*copilotAdminOutput, error) {
			out, err := s.copilot.SetWebSearch(ctx, in.Body.Tool)
			return &copilotAdminOutput{Body: out}, err
		})

	register(s, op("admin-copilot-people-models", http.MethodPut, "/admin/copilot/people-models", "Choose the chat and image models people may pick besides the defaults"), AdminFresh,
		func(ctx context.Context, in *copilotPeopleModelsInput) (*copilotAdminOutput, error) {
			out, err := s.copilot.SetPeopleModels(ctx, in.Body.Models, in.Body.ImageModels)
			return &copilotAdminOutput{Body: out}, err
		})

	register(s, op("admin-copilot-image-model", http.MethodPut, "/admin/copilot/image-model", "Choose the image model the Copilot makes and changes pictures with (none: the image tools are off)"), AdminFresh,
		func(ctx context.Context, in *copilotImageModelInput) (*copilotAdminOutput, error) {
			out, err := s.copilot.SetImageModel(ctx, in.Body.Model)
			return &copilotAdminOutput{Body: out}, err
		})

	// A picture the Copilot made (a figure, or one from the image model),
	// by its key, which only the chat carries: for the chat's owner, or
	// for anyone signed in while the chat is shared by link. Served as a
	// picture with the sandboxing policy every file gets, so even an SVG
	// opened on its own runs nothing (it was sanitised when drawn, too).
	register(s, huma.Operation{OperationID: "copilot-picture", Method: http.MethodGet, Path: "/copilot/pictures/{key}", Tags: tags,
		Summary:   "A picture the Copilot made in a chat",
		Responses: map[string]*huma.Response{"200": {Description: "The picture", Content: map[string]*huma.MediaType{"image/svg+xml": {}, "image/png": {}, "image/jpeg": {}, "image/webp": {}}}}}, Member,
		func(ctx context.Context, in *copilotPictureInput) (*huma.StreamResponse, error) {
			data, ctype, name, err := s.copilot.Picture(ctx, principal(ctx).User.ID, in.Key, in.Theme == "dark")
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", ctype)
				if in.Download {
					hctx.SetHeader("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
				}
				hctx.SetHeader("X-Content-Type-Options", "nosniff")
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox")
				// A picture never changes under its key.
				hctx.SetHeader("Cache-Control", "private, max-age=31536000, immutable")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(data)
			}}, nil
		})

	// A presentation the Copilot makes in a chat, by its key (which only
	// the chat carries): for its person, or for anyone signed in while
	// the chat is shared by link. Its slides are pictures drawn from it
	// (SVG, sanitised, served as files are), its file the .pptx; saving
	// it into Files is its person's alone.
	register(s, op("copilot-presentation", http.MethodGet, "/copilot/presentations/{key}", "A presentation the Copilot makes in a chat: its outline and how each slide stands"), Member,
		func(ctx context.Context, in *copilotPresentationInput) (*copilotPresentationOutput, error) {
			v, err := s.copilot.Presentation(ctx, principal(ctx).User.ID, in.Key)
			return &copilotPresentationOutput{Body: v}, err
		})
	register(s, huma.Operation{OperationID: "copilot-presentation-slide", Method: http.MethodGet, Path: "/copilot/presentations/{key}/slides/{n}", Tags: tags,
		Summary:   "One slide of a presentation the Copilot makes, as a picture",
		Responses: map[string]*huma.Response{"200": {Description: "The slide", Content: map[string]*huma.MediaType{"image/svg+xml": {}}}}}, Member,
		func(ctx context.Context, in *copilotPresentationSlideInput) (*huma.StreamResponse, error) {
			data, err := s.copilot.PresentationSlide(ctx, principal(ctx).User.ID, in.Key, in.N)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "image/svg+xml")
				hctx.SetHeader("X-Content-Type-Options", "nosniff")
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox")
				// The card asks with the slide's version in the address
				// (?v=), so a slide redrawn is a new address.
				hctx.SetHeader("Cache-Control", "private, max-age=86400")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(data)
			}}, nil
		})
	register(s, huma.Operation{OperationID: "copilot-presentation-file", Method: http.MethodGet, Path: "/copilot/presentations/{key}/file", Tags: tags,
		Summary:   "A presentation the Copilot made, as its .pptx",
		Responses: map[string]*huma.Response{"200": {Description: "The presentation", Content: map[string]*huma.MediaType{pptxType: {}}}}}, Member,
		func(ctx context.Context, in *copilotPresentationInput) (*huma.StreamResponse, error) {
			data, name, err := s.copilot.PresentationFile(ctx, principal(ctx).User.ID, in.Key)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", pptxType)
				hctx.SetHeader("Content-Disposition", contentDisposition("attachment", name))
				hctx.SetHeader("X-Content-Type-Options", "nosniff")
				hctx.SetHeader("Cache-Control", "private, no-store")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(data)
			}}, nil
		})
	register(s, op("copilot-presentation-save", http.MethodPost, "/copilot/presentations/{key}/save", "Save a presentation the Copilot made into your files"), Member,
		func(ctx context.Context, in *copilotPresentationSaveInput) (*copilotPresentationSaveOutput, error) {
			saved, err := s.copilot.SavePresentation(ctx, cuser(principal(ctx)), in.Key, in.Body.Folder, in.Body.Name)
			return &copilotPresentationSaveOutput{Body: saved}, err
		})

	// A report the Copilot makes in a chat (step P6), by its key: as a
	// presentation is, its file the .docx.
	register(s, op("copilot-report", http.MethodGet, "/copilot/reports/{key}", "A report the Copilot makes in a chat: its outline and how each section stands"), Member,
		func(ctx context.Context, in *copilotPresentationInput) (*copilotReportOutput, error) {
			v, err := s.copilot.Report(ctx, principal(ctx).User.ID, in.Key)
			return &copilotReportOutput{Body: v}, err
		})
	register(s, huma.Operation{OperationID: "copilot-report-file", Method: http.MethodGet, Path: "/copilot/reports/{key}/file", Tags: tags,
		Summary:   "A report the Copilot made, as its .docx",
		Responses: map[string]*huma.Response{"200": {Description: "The report", Content: map[string]*huma.MediaType{docxType: {}}}}}, Member,
		func(ctx context.Context, in *copilotPresentationInput) (*huma.StreamResponse, error) {
			data, name, err := s.copilot.ReportFile(ctx, principal(ctx).User.ID, in.Key)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", docxType)
				hctx.SetHeader("Content-Disposition", contentDisposition("attachment", name))
				hctx.SetHeader("X-Content-Type-Options", "nosniff")
				hctx.SetHeader("Cache-Control", "private, no-store")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(data)
			}}, nil
		})
	register(s, op("copilot-report-save", http.MethodPost, "/copilot/reports/{key}/save", "Save a report the Copilot made into your files"), Member,
		func(ctx context.Context, in *copilotPresentationSaveInput) (*copilotPresentationSaveOutput, error) {
			saved, err := s.copilot.SaveReport(ctx, cuser(principal(ctx)), in.Key, in.Body.Folder, in.Body.Name)
			return &copilotPresentationSaveOutput{Body: saved}, err
		})

	// An infographic the Copilot makes in a chat (step P7), by its key:
	// its picture an SVG drawn from it (sanitised, served as files are),
	// its file the PNG.
	register(s, op("copilot-infographic", http.MethodGet, "/copilot/infographics/{key}", "An infographic the Copilot makes in a chat: its outline and how it stands"), Member,
		func(ctx context.Context, in *copilotPresentationInput) (*copilotInfographicOutput, error) {
			v, err := s.copilot.Infographic(ctx, principal(ctx).User.ID, in.Key)
			return &copilotInfographicOutput{Body: v}, err
		})
	register(s, huma.Operation{OperationID: "copilot-infographic-picture", Method: http.MethodGet, Path: "/copilot/infographics/{key}/picture", Tags: tags,
		Summary:   "An infographic the Copilot made, as a picture (SVG)",
		Responses: map[string]*huma.Response{"200": {Description: "The infographic", Content: map[string]*huma.MediaType{"image/svg+xml": {}}}}}, Member,
		func(ctx context.Context, in *copilotPresentationInput) (*huma.StreamResponse, error) {
			data, err := s.copilot.InfographicPicture(ctx, principal(ctx).User.ID, in.Key)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "image/svg+xml")
				hctx.SetHeader("X-Content-Type-Options", "nosniff")
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox")
				hctx.SetHeader("Cache-Control", "private, no-store")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(data)
			}}, nil
		})
	register(s, huma.Operation{OperationID: "copilot-infographic-file", Method: http.MethodGet, Path: "/copilot/infographics/{key}/file", Tags: tags,
		Summary:   "An infographic the Copilot made, as its PNG",
		Responses: map[string]*huma.Response{"200": {Description: "The infographic", Content: map[string]*huma.MediaType{"image/png": {}}}}}, Member,
		func(ctx context.Context, in *copilotPresentationInput) (*huma.StreamResponse, error) {
			data, name, mime, err := s.copilot.InfographicFile(ctx, principal(ctx).User.ID, in.Key)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", mime)
				hctx.SetHeader("Content-Disposition", contentDisposition("attachment", name))
				hctx.SetHeader("X-Content-Type-Options", "nosniff")
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; sandbox")
				hctx.SetHeader("Cache-Control", "private, no-store")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(data)
			}}, nil
		})
	register(s, op("copilot-infographic-save", http.MethodPost, "/copilot/infographics/{key}/save", "Save an infographic the Copilot made into your files"), Member,
		func(ctx context.Context, in *copilotPresentationSaveInput) (*copilotPresentationSaveOutput, error) {
			saved, err := s.copilot.SaveInfographic(ctx, cuser(principal(ctx)), in.Key, in.Body.Folder, in.Body.Name)
			return &copilotPresentationSaveOutput{Body: saved}, err
		})

	register(s, op("copilot-presentation-theme", http.MethodPost, "/copilot/presentations/{key}/theme", "Draw a presentation the Copilot made in another theme (no model call)"), Member,
		func(ctx context.Context, in *copilotPresentationThemeInput) (*copilotPresentationOutput, error) {
			v, err := s.copilot.SetPresentationTheme(ctx, cuser(principal(ctx)), in.Key, in.Body.Theme)
			return &copilotPresentationOutput{Body: v}, err
		})

	register(s, op("copilot-chats", http.MethodGet, "/copilot/chats", "Your chats, newest first, a page at a time; or those whose words match"), Member,
		func(ctx context.Context, in *copilotChatsInput) (*copilotChatsOutput, error) {
			lq := copilot.ListQuery{Q: in.Q, Folder: in.Folder, Archived: in.Archived, Before: in.Before, Limit: in.Limit}
			if in.Pinned != "" {
				lq.Pinned = new(in.Pinned == "true")
			}
			if in.Before == "" && in.Q == "" {
				// The Copilot opening: everyone has its folder in
				// their files from then on (copilot.OpenFolder).
				s.copilot.OpenFolder(ctx, cuser(principal(ctx)))
			}
			list, err := s.copilot.Chats(ctx, principal(ctx).User.ID, lq)
			return &copilotChatsOutput{Body: list}, err
		})
	register(s, op("copilot-chat", http.MethodGet, "/copilot/chats/{id}", "One of your chats: the branch shown, or the newest turns of it"), CopilotChat,
		func(ctx context.Context, in *copilotChatInput) (*copilotChatOutput, error) {
			c, err := s.copilot.Chat(ctx, principal(ctx).User.ID, in.ID, copilot.View{At: in.At, Turns: in.Turns, Before: in.Before})
			return &copilotChatOutput{Body: c}, err
		})
	register(s, op("copilot-chat-change", http.MethodPatch, "/copilot/chats/{id}", "Rename a chat, move it to a folder, pin or archive it"), CopilotChat,
		func(ctx context.Context, in *copilotPatchInput) (*copilotChatInfoOutput, error) {
			c, err := s.copilot.Patch(ctx, principal(ctx).User.ID, in.ID, copilot.ChatPatch{Title: in.Body.Title, Folder: in.Body.Folder,
				Pinned: in.Body.Pinned, Archived: in.Body.Archived})
			return &copilotChatInfoOutput{Body: c}, err
		})
	register(s, op("copilot-chat-branch", http.MethodPost, "/copilot/chats/{id}/branch", "Show another version of a question or another answer, and keep it shown"), CopilotChat,
		func(ctx context.Context, in *copilotBranchInput) (*copilotChatOutput, error) {
			c, err := s.copilot.Branch(ctx, principal(ctx).User.ID, in.ID, in.Body.Message, in.Body.Run, copilot.View{Turns: in.Turns, Before: in.Before})
			return &copilotChatOutput{Body: c}, err
		})
	register(s, huma.Operation{OperationID: "copilot-chat-stop", Method: http.MethodPost, Path: "/copilot/chats/{id}/stop", Tags: tags,
		Summary: "Stop the answer being written in a chat (from any tab or device)", DefaultStatus: 204}, CopilotChat,
		func(ctx context.Context, in *copilotChatPath) (*empty, error) {
			return &empty{}, s.copilot.Stop(ctx, principal(ctx).User.ID, in.ID)
		})
	register(s, op("copilot-chat-share", http.MethodPut, "/copilot/chats/{id}/share", "Share a chat by link (read only, for signed-in people) or stop sharing it"), CopilotChat,
		func(ctx context.Context, in *copilotShareInput) (*copilotChatInfoOutput, error) {
			c, err := s.copilot.Share(ctx, principal(ctx).User.ID, in.ID, in.Body.On)
			return &copilotChatInfoOutput{Body: c}, err
		})
	sv := op("copilot-answer-save", http.MethodPost, "/copilot/chats/{id}/runs/{run}/save", "Save an answer, with the sources it cites, as a Markdown, PDF or Office file in your files")
	sv.DefaultStatus = 201
	register(s, sv, CopilotChat,
		func(ctx context.Context, in *copilotSaveInput) (*copilotSavedOutput, error) {
			n, err := s.copilot.SaveAnswer(ctx, cuser(principal(ctx)), in.ID, in.Run, in.Body)
			out := &copilotSavedOutput{}
			out.Body.ID, out.Body.Path, out.Body.Name = n.ID, n.Path, n.Name
			return out, err
		})
	sp := op("copilot-picture-save", http.MethodPost, "/copilot/pictures/{key}/save", "Save a picture of one of your chats in your Copilot folder")
	sp.DefaultStatus = 201
	register(s, sp, Member,
		func(ctx context.Context, in *copilotPicturePath) (*copilotSavedOutput, error) {
			n, err := s.copilot.SavePicture(ctx, cuser(principal(ctx)), in.Key)
			out := &copilotSavedOutput{}
			out.Body.ID, out.Body.Path, out.Body.Name = n.ID, n.Path, n.Name
			return out, err
		})
	// A page the Copilot made in a chat (make_page, edit_page), by its
	// key, as a picture is: for its person, or for anyone signed in while
	// the chat is shared by link. Served only with htmlpage's policy, so
	// in the chat's frame or opened alone (framed there too) it is an
	// origin of its own with no network: its script runs and can never act
	// as the viewer.
	register(s, huma.Operation{OperationID: "copilot-page", Method: http.MethodGet, Path: "/copilot/pages/{key}", Tags: tags,
		Summary:   "An interactive page the Copilot made in a chat, sandboxed",
		Responses: map[string]*huma.Response{"200": {Description: "The page", Content: map[string]*huma.MediaType{"text/html": {}}}}}, Member,
		func(ctx context.Context, in *copilotPageInput) (*huma.StreamResponse, error) {
			html, name, err := s.copilot.Page(ctx, principal(ctx).User.ID, in.Key)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				for k, v := range htmlpage.Headers {
					hctx.SetHeader(k, v)
				}
				if in.Alone && !in.Download {
					hctx.SetHeader("Content-Security-Policy", htmlpage.AlonePolicy)
					html = htmlpage.Alone(strings.TrimSuffix(name, ".html"), "/api/v1/copilot/pages/"+in.Key)
				}
				if in.Download {
					hctx.SetHeader("Content-Disposition", contentDisposition("attachment", name))
				}
				// A page never changes under its key (an edit is a new page).
				hctx.SetHeader("Cache-Control", "private, max-age=31536000, immutable")
				hctx.SetStatus(http.StatusOK)
				_, _ = io.WriteString(hctx.BodyWriter(), html)
			}}, nil
		})
	spg := op("copilot-page-save", http.MethodPost, "/copilot/pages/{key}/save", "Save a page of one of your chats in your Copilot folder")
	spg.DefaultStatus = 201
	register(s, spg, Member,
		func(ctx context.Context, in *copilotPicturePath) (*copilotSavedOutput, error) {
			n, err := s.copilot.SavePage(ctx, cuser(principal(ctx)), in.Key)
			out := &copilotSavedOutput{}
			out.Body.ID, out.Body.Path, out.Body.Name = n.ID, n.Path, n.Name
			return out, err
		})
	register(s, huma.Operation{OperationID: "copilot-chat-delete", Method: http.MethodDelete, Path: "/copilot/chats/{id}", Tags: tags,
		Summary: "Delete a chat with every branch in it", DefaultStatus: 204}, CopilotChat,
		func(ctx context.Context, in *copilotChatPath) (*empty, error) {
			return &empty{}, s.copilot.Delete(ctx, principal(ctx).User.ID, in.ID)
		})
	register(s, op("copilot-shared", http.MethodGet, "/copilot/shared/{token}", "A chat someone shared by link"), Member,
		func(ctx context.Context, in *copilotSharedInput) (*copilotChatOutput, error) {
			c, err := s.copilot.Shared(ctx, in.Token, copilot.View{Turns: in.Turns, Before: in.Before})
			return &copilotChatOutput{Body: c}, err
		})

	register(s, op("copilot-folders", http.MethodGet, "/copilot/folders", "Your chat folders"), Member,
		func(ctx context.Context, _ *empty) (*copilotFoldersOutput, error) {
			f, err := s.copilot.Folders(ctx, principal(ctx).User.ID)
			out := &copilotFoldersOutput{}
			out.Body.Folders = f
			return out, err
		})
	register(s, huma.Operation{OperationID: "copilot-folder-create", Method: http.MethodPost, Path: "/copilot/folders", Tags: tags,
		Summary: "Make a chat folder", DefaultStatus: 201}, Member,
		func(ctx context.Context, in *copilotFolderCreateInput) (*copilotFolderOutput, error) {
			f, err := s.copilot.CreateFolder(ctx, principal(ctx).User.ID, in.Body.Name, in.Body.Parent)
			return &copilotFolderOutput{Body: f}, err
		})
	register(s, op("copilot-folder-change", http.MethodPatch, "/copilot/folders/{folder}", "Rename, move or reorder a chat folder"), CopilotFolder,
		func(ctx context.Context, in *copilotFolderChangeInput) (*copilotFolderOutput, error) {
			f, err := s.copilot.ChangeFolder(ctx, principal(ctx).User.ID, in.Folder, copilot.FolderChange{Name: in.Body.Name, Parent: in.Body.Parent, Position: in.Body.Position})
			return &copilotFolderOutput{Body: f}, err
		})
	register(s, op("copilot-folder-project", http.MethodPut, "/copilot/folders/{folder}/project", "Make a chat folder a project: instructions and files every chat in it is told"), CopilotFolder,
		func(ctx context.Context, in *copilotFolderProjectInput) (*copilotFolderOutput, error) {
			f, err := s.copilot.SetProject(ctx, cuser(principal(ctx)), in.Folder, in.Body.Instructions, in.Body.Files)
			return &copilotFolderOutput{Body: f}, err
		})
	register(s, huma.Operation{OperationID: "copilot-folder-delete", Method: http.MethodDelete, Path: "/copilot/folders/{folder}", Tags: tags,
		Summary: "Delete a chat folder and the folders in it (their chats stay, in no folder)", DefaultStatus: 204}, CopilotFolder,
		func(ctx context.Context, in *copilotFolderPath) (*empty, error) {
			return &empty{}, s.copilot.DeleteFolder(ctx, principal(ctx).User.ID, in.Folder)
		})

	register(s, huma.Operation{OperationID: "copilot-attach", Method: http.MethodPost, Path: "/copilot/attachments", Tags: tags,
		Summary: "Attach one of your files to the next question (read now, sent with it)", DefaultStatus: 201}, Member,
		func(ctx context.Context, in *copilotAttachInput) (*copilotAttachmentOutput, error) {
			a, err := s.copilot.Attach(ctx, cuser(principal(ctx)), in.Body.File)
			return &copilotAttachmentOutput{Body: a}, err
		})
	register(s, huma.Operation{OperationID: "copilot-upload", Method: http.MethodPost, Path: "/copilot/attachments/upload", Tags: tags,
		Summary: "Upload a file from the device into your Copilot uploads folder and attach it", DefaultStatus: 201}, Member,
		func(ctx context.Context, in *copilotUploadInput) (*copilotAttachmentOutput, error) {
			if in.size > copilot.MaxUpload {
				return nil, errUploadSize
			}
			a, err := s.copilot.Upload(ctx, cuser(principal(ctx)), in.Name, &capped{r: in.body, left: copilot.MaxUpload, tooLarge: errUploadSize}, in.size)
			return &copilotAttachmentOutput{Body: a}, err
		})
	register(s, op("copilot-attachment", http.MethodGet, "/copilot/attachments/{attachment}", "An attachment as it stands (one being checked for viruses is read again)"), CopilotAttachment,
		func(ctx context.Context, in *copilotAttachmentPath) (*copilotAttachmentOutput, error) {
			a, err := s.copilot.Attachment(ctx, cuser(principal(ctx)), in.Attachment)
			return &copilotAttachmentOutput{Body: a}, err
		})
	register(s, huma.Operation{OperationID: "copilot-attachment-preview", Method: http.MethodGet, Path: "/copilot/attachments/{attachment}/preview", Tags: tags,
		Summary:   "A small preview of an attached picture (JPEG or PNG)",
		Responses: map[string]*huma.Response{"200": {Description: "The preview", Content: map[string]*huma.MediaType{"image/jpeg": {}, "image/png": {}}}}}, CopilotAttachment,
		func(ctx context.Context, in *copilotAttachmentPreviewInput) (*huma.StreamResponse, error) {
			data, ctype, etag, err := s.copilot.AttachmentPreview(ctx, cuser(principal(ctx)), in.Attachment, in.W)
			if errors.Is(err, files.ErrNoPreview) {
				return nil, fault.New(404, "no_preview", "No preview")
			}
			if err != nil {
				return nil, err
			}
			tag := `"` + etag + "-" + strconv.Itoa(files.PreviewSize(in.W)) + `"`
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("ETag", tag)
				hctx.SetHeader("Cache-Control", "private, no-cache")
				if in.IfNoneMatch == tag {
					hctx.SetStatus(http.StatusNotModified)
					return
				}
				hctx.SetHeader("Content-Type", ctype)
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(data)
			}}, nil
		})
	register(s, huma.Operation{OperationID: "copilot-unattach", Method: http.MethodDelete, Path: "/copilot/attachments/{attachment}", Tags: tags,
		Summary: "Take an attachment off the next question (the file stays)", DefaultStatus: 204}, CopilotAttachment,
		func(ctx context.Context, in *copilotAttachmentPath) (*empty, error) {
			return &empty{}, s.copilot.Unattach(ctx, cuser(principal(ctx)), in.Attachment)
		})

	register(s, huma.Operation{OperationID: "copilot-send", Method: http.MethodPost, Path: "/copilot/send", Tags: tags, Responses: stream,
		Summary: "Send a question (to a chat, or a new one) and stream the turn"}, Member,
		func(ctx context.Context, in *copilotSendInput) (*huma.StreamResponse, error) {
			p := cuser(principal(ctx))
			b := in.Body
			req := copilot.SendRequest{Chat: b.Chat, Folder: b.Folder, Text: b.Text, Page: b.Page, After: b.After, Edit: b.Edit, Seen: b.Seen,
				Model: b.Model, Key: b.Key, Pictures: b.Pictures, Attachments: b.Attachments, Document: b.Document}
			if b.Open != nil {
				req.Open = &copilot.OpenFile{ID: b.Open.File, In: b.Open.In}
			}
			return s.chatStream(func(ctx context.Context, emit copilot.Emit) error {
				return s.copilot.Send(ctx, p, req, emit)
			}), nil
		})
	register(s, huma.Operation{OperationID: "office-assistant-task", Method: http.MethodPost, Path: "/office/assistant/task", Tags: tags, Responses: stream,
		Summary: "One quick action of the Office editor's AI Tools (nothing stored): its text streamed as text events, then done with the model"}, Member,
		func(ctx context.Context, in *officeTaskInput) (*huma.StreamResponse, error) {
			p := cuser(principal(ctx))
			b := in.Body
			return s.copilotStream(func(ctx context.Context, emit copilot.Emit) error {
				start := time.Now()
				first := 0
				res, err := s.copilot.DocTask(ctx, p, copilot.DocTask{Model: b.Model, System: b.System, User: b.User}, func(t string) {
					if first == 0 {
						first = max(1, int(time.Since(start).Milliseconds()))
					}
					emit(copilot.TurnEvent{Type: "text", Text: t})
				})
				if err != nil {
					return err
				}
				emit(copilot.TurnEvent{Type: "done", FirstMs: first, Run: &copilot.RunInfo{Model: res.Model, State: "done",
					TokensIn: res.Usage.PromptTokens, TokensOut: res.Usage.CompletionTokens, TookMs: int(time.Since(start).Milliseconds())}})
				return nil
			}), nil
		})
	register(s, huma.Operation{OperationID: "copilot-regenerate", Method: http.MethodPost, Path: "/copilot/chats/{id}/regenerate", Tags: tags, Responses: stream,
		Summary: "Answer a question again (beside its other answers; with another model if named) and stream the turn"}, CopilotChat,
		func(ctx context.Context, in *copilotRegenerateInput) (*huma.StreamResponse, error) {
			p := cuser(principal(ctx))
			return s.chatStream(func(ctx context.Context, emit copilot.Emit) error {
				return s.copilot.Regenerate(ctx, p, in.ID, in.Body.Message, in.Body.Model, emit)
			}), nil
		})
	register(s, huma.Operation{OperationID: "copilot-decide", Method: http.MethodPost, Path: "/copilot/chats/{id}/actions/{action}", Tags: tags, Responses: stream,
		Summary: "Run or decline a proposed action, and stream the rest of the turn"}, CopilotChat,
		func(ctx context.Context, in *copilotDecideInput) (*huma.StreamResponse, error) {
			p := cuser(principal(ctx))
			return s.chatStream(func(ctx context.Context, emit copilot.Emit) error {
				return s.copilot.Decide(ctx, p, in.ID, in.Action, in.Body.Run, emit)
			}), nil
		})
	register(s, huma.Operation{OperationID: "copilot-continue", Method: http.MethodPost, Path: "/copilot/chats/{id}/runs/{run}/continue", Tags: tags, Responses: stream,
		Summary: "Go on with an answer that ended before it had finished (at a limit, stopped or failed; the last of its branch) and stream the rest of the turn"}, CopilotChat,
		func(ctx context.Context, in *copilotContinueInput) (*huma.StreamResponse, error) {
			p := cuser(principal(ctx))
			return s.chatStream(func(ctx context.Context, emit copilot.Emit) error {
				return s.copilot.Continue(ctx, p, in.ID, in.Run, emit)
			}), nil
		})
}
