package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/office"
	"hearth/internal/proofing"
	"hearth/internal/readaudit"
)

// Office (internal/office): opening documents, new documents and
// templates, the admins' and each person's settings, fonts, the WOPI host
// the engines call, and the gateway the editor's assistant reaches models
// through. The WOPI routes carry the WOPI access level: the one check
// (office.Authorize, from the access middleware) runs before any of them.

type officeOpenInput struct{ Body office.OpenRequest }

type officeSessionOutput struct{ Body office.OfficeSession }
type officeStandbyInput struct{ Body office.StandbyRequest }
type officeStandbyOutput struct{ Body office.Standby }

type officeCapsOutput struct{ Body office.Capabilities }

type officePictureInput struct {
	FileID int64 `path:"id" doc:"The picture's file id"`
}

type officePictureOutput struct {
	Body struct {
		URL string `json:"url" doc:"The picture as a data: address (JPEG, PNG or GIF)"`
	}
}

// errViewOnlyPicture refuses a picture that is shown to this person with a
// watermark only: in a document it would leave without one.
var errViewOnlyPicture = fault.New(403, "view_only", "This picture is shared with you to view only, so it cannot be put in a document")

type officeSourceInput struct {
	Body struct {
		FileID int64  `json:"fileId" doc:"The chosen file"`
		Kind   string `json:"kind" enum:"spreadsheet,document" doc:"What the editor asked for"`
	}
}

type officeSourceOutput struct{ Body office.OfficeSource }

// errViewOnlyFile is errViewOnlyPicture for a list or a document.
var errViewOnlyFile = fault.New(403, "view_only", "This file is shared with you to view only, so it cannot be used in a document")

type officeAdminOutput struct{ Body office.AdminView }

type officeAdminInput struct{ Body office.OfficeSettings }

type officePersonalOutput struct{ Body office.OfficePersonal }

type officePersonalInput struct{ Body office.OfficePersonalInput }

type officeNewInput struct{ Body office.NewDocument }

// officeSaveInput names the open document.
type officeSaveInput struct {
	Body struct {
		File int64 `json:"file" doc:"The document's file id"`
	}
}

// officeCopyInput names the tab: the end of its access token.
type officeCopyInput struct {
	Session string `path:"session" minLength:"12" maxLength:"12" doc:"The end of the open document's access token"`
}

type officeCopyOutput struct {
	Body struct {
		Copy *office.Copy `json:"copy,omitempty"`
	}
}

// officeRepairInput names the damaged file.
type officeRepairInput struct {
	Body struct {
		File int64 `json:"file" doc:"The damaged file's id"`
	}
}

// officeRepairOutput is the repaired copy and what it lacks.
type officeRepairOutput struct {
	Body struct {
		// File is the repaired copy; absent when the file was intact.
		File *FileItem `json:"file,omitempty"`
		// Lost lists in plain words what the copy does not have.
		Lost []string `json:"lost"`
		// Intact: nothing was damaged, so no copy was made.
		Intact bool `json:"intact"`
	}
}

type officeTemplatesOutput struct {
	Body struct {
		Templates []office.Template `json:"templates"`
	}
}

type officeTemplateOutput struct{ Body office.Template }

type officeFontsOutput struct {
	Body struct {
		Fonts []office.Font `json:"fonts"`
	}
}

type officeFontOutput struct{ Body office.Font }

// officeUpload is an uploaded template or font: its name in the query, the
// file as the body (at most 20 MB, read whole: both are small).
type officeUpload struct {
	Name string `query:"name" minLength:"1" maxLength:"250"`
	streamBody
}

// publicOfficeInput opens a document through a link: the file's path in
// the link ("/" for a link to one file), and who the visitor is.
type publicOfficeInput struct {
	tokenParam
	linkAuth
	Body struct {
		office.OpenRequest
		Path string `json:"path,omitempty" maxLength:"4096"`
		// Visitor is a per-browser id the page keeps; Name what co-editors
		// see.
		Visitor string `json:"visitor" minLength:"8" maxLength:"64"`
		Name    string `json:"name,omitempty" maxLength:"64"`
	}
}

// wopiFileInput is a WOPI request: the file id and the token (checked by
// the access middleware), and the WOPI headers the operations read.
type wopiFileInput struct {
	ID          int64  `path:"id"`
	AccessToken string `query:"access_token" maxLength:"200"`
	Override    string `header:"X-WOPI-Override" maxLength:"40"`
	Lock        string `header:"X-WOPI-Lock" maxLength:"1024"`
	OldLock     string `header:"X-WOPI-OldLock" maxLength:"1024"`
	MaxExpected int64  `header:"X-WOPI-MaxExpectedSize"`
	Suggested   string `header:"X-WOPI-SuggestedTarget" maxLength:"1024"`
	Relative    string `header:"X-WOPI-RelativeTarget" maxLength:"1024"`
	Overwrite   bool   `header:"X-WOPI-OverwriteRelativeTarget"`
	Requested   string `header:"X-WOPI-RequestedName" maxLength:"1024"`
	// ExitSave: "true" on the engine's save after the last editor left;
	// Modified: "true" when something changed since it last saved. The
	// engine leaves out a header that would say false.
	ExitSave string `header:"X-LOOL-WOPI-IsExitSave" maxLength:"8"`
	Modified string `header:"X-LOOL-WOPI-IsModifiedByUser" maxLength:"8"`
	streamBody
}

// writeReply writes an office.Reply as it is.
func writeReply(r office.Reply) *huma.StreamResponse {
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		for k, v := range r.Header {
			hctx.SetHeader(k, v)
		}
		hctx.SetHeader("Cache-Control", "no-store")
		switch {
		case r.Body != nil:
			defer r.Body.Close()
			if r.Length >= 0 {
				hctx.SetHeader("Content-Length", strconv.FormatInt(r.Length, 10))
			}
			hctx.SetStatus(r.Status)
			w := hctx.BodyWriter()
			// An answer the model writes as it goes is passed on as it comes.
			if f, ok := w.(http.Flusher); ok {
				buf := make([]byte, 32<<10)
				for {
					n, err := r.Body.Read(buf)
					if n > 0 {
						_, _ = w.Write(buf[:n])
						f.Flush()
					}
					if err != nil {
						return
					}
				}
			}
			_, _ = io.Copy(w, r.Body)
		case r.JSON != nil:
			hctx.SetHeader("Content-Type", "application/json")
			hctx.SetStatus(r.Status)
			_ = json.NewEncoder(hctx.BodyWriter()).Encode(r.JSON)
		default:
			hctx.SetStatus(r.Status)
		}
	}}
}

// wopiOp wraps a WOPI operation: it gets the request's office.Access.
func (s *Server) wopiOp(fn func(context.Context, *office.Access, *wopiFileInput) (office.Reply, error)) func(context.Context, *wopiFileInput) (*huma.StreamResponse, error) {
	return func(ctx context.Context, in *wopiFileInput) (*huma.StreamResponse, error) {
		r, err := fn(ctx, wopiAccessOf(ctx), in)
		if err != nil {
			return nil, err
		}
		return writeReply(r), nil
	}
}

// readSmall reads an upload body of at most limit bytes.
func readSmall(b streamBody, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(b.body, limit+1))
	if err != nil {
		return nil, fault.New(400, "bad_upload", "The file did not arrive whole")
	}
	if int64(len(data)) > limit {
		return nil, fault.New(413, "too_large", "The file is too large")
	}
	return data, nil
}

// newVisitorID is a link visitor's id when the page has none yet.
func newVisitorID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) registerOffice() {
	tags := []string{"Office"}
	wopiTags := []string{"WOPI"}
	stream := map[string]*huma.Response{"200": {Description: "As the WOPI specification says", Content: map[string]*huma.MediaType{"application/octet-stream": {}}}}

	// --- People ---------------------------------------------------------

	register(s, huma.Operation{OperationID: "office-capabilities", Method: http.MethodGet, Path: "/office/capabilities", Tags: tags,
		Summary: "Whether Office is available to you, which files open in it, and the format of new documents"}, Browser,
		func(ctx context.Context, _ *struct{}) (*officeCapsOutput, error) {
			return &officeCapsOutput{Body: s.office.Capabilities(ctx, principal(ctx).User.ID)}, nil
		})

	// Spelling and grammar for the editor's add-in (internal/proofing):
	// the text goes from the editor to Hearth's page, here, and on to
	// Hearth's own LanguageTool; never to anyone else.
	register(s, huma.Operation{OperationID: "office-proofing-languages", Method: http.MethodGet, Path: "/office/proofing/languages", Tags: tags,
		Summary: "The languages spelling and grammar are checked in"}, Browser,
		func(ctx context.Context, _ *struct{}) (*proofingLanguagesOutput, error) {
			langs, err := s.proofing.Languages(ctx)
			out := &proofingLanguagesOutput{}
			out.Body.Languages = langs
			return out, err
		})
	register(s, huma.Operation{OperationID: "office-proofing-check", Method: http.MethodPost, Path: "/office/proofing/check", Tags: tags,
		Summary: "Check a piece of text's spelling and grammar (nothing kept)"}, Browser,
		func(ctx context.Context, in *proofingCheckInput) (*proofingCheckOutput, error) {
			res, err := s.proofing.Check(ctx, in.Body.Text, in.Body.Language)
			return &proofingCheckOutput{Body: res}, err
		})

	register(s, huma.Operation{OperationID: "office-open", Method: http.MethodPost, Path: "/office/open", Tags: tags,
		Summary: "Open a document: the engine's address and the form to post to it (an access token for this file and you)"}, Browser,
		func(ctx context.Context, in *officeOpenInput) (*officeSessionOutput, error) {
			out, err := s.office.OpenForPerson(ctx, principal(ctx).User, in.Body)
			s.opened(ctx, principal(ctx), in.Body.FileID, err)
			return &officeSessionOutput{Body: out}, err
		})

	register(s, huma.Operation{OperationID: "office-standby", Method: http.MethodPost, Path: "/office/standby", Tags: tags,
		Summary: "What keeping an editor ready for a file type needs: the engine's edit page and your editor settings (no file, no token)"}, Browser,
		func(ctx context.Context, in *officeStandbyInput) (*officeStandbyOutput, error) {
			out, err := s.office.StandbyFor(ctx, principal(ctx).User, in.Body)
			return &officeStandbyOutput{Body: out}, err
		})

	// "From Hearth" in the editor's picture menus: the page asks with the
	// person's own session and hands the engine the bytes, so the engine
	// needs neither a token nor an address of the file.
	register(s, huma.Operation{OperationID: "office-picture", Method: http.MethodGet, Path: "/office/pictures/{id}", Tags: tags,
		Summary: "A picture from your Files, ready to put in an Office document"}, Browser,
		func(ctx context.Context, in *officePictureInput) (*officePictureOutput, error) {
			p := principal(ctx)
			u := fuser(p)
			nodes, err := s.files.ByIDs(ctx, u, []int64{in.FileID})
			if err != nil {
				return nil, err
			}
			if len(nodes) == 0 {
				return nil, files.ErrNotFound
			}
			n := nodes[0]
			if markOfViewer(p, n, time.Now()) != nil {
				return nil, errViewOnlyPicture
			}
			b, mime, err := s.pictures.ForDocument(ctx, u, n)
			if err != nil {
				return nil, err
			}
			s.reads.File(ctx, u.ID, n.ID, n.Name, readaudit.Downloaded)
			out := &officePictureOutput{}
			out.Body.URL = "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(b)
			return out, nil
		})

	// "From Hearth" in the editor's mail merge and Compare: the engine
	// fetches the file itself (internal/office source.go).
	register(s, huma.Operation{OperationID: "office-source", Method: http.MethodPost, Path: "/office/sources", Tags: tags,
		Summary: "Let the editor fetch one of your files for a mail merge or to compare with"}, Browser,
		func(ctx context.Context, in *officeSourceInput) (*officeSourceOutput, error) {
			p := principal(ctx)
			u := fuser(p)
			nodes, err := s.files.ByIDs(ctx, u, []int64{in.Body.FileID})
			if err != nil {
				return nil, err
			}
			if len(nodes) == 0 {
				return nil, files.ErrNotFound
			}
			n := nodes[0]
			if markOfViewer(p, n, time.Now()) != nil {
				return nil, errViewOnlyFile
			}
			out, err := s.office.SourceFor(ctx, u, n, in.Body.Kind)
			if err != nil {
				return nil, err
			}
			s.reads.File(ctx, u.ID, n.ID, n.Name, readaudit.Downloaded)
			return &officeSourceOutput{Body: out}, nil
		})

	register(s, huma.Operation{OperationID: "office-new", Method: http.MethodPost, Path: "/office/new", Tags: tags, DefaultStatus: 201,
		Summary: "Make a new document, spreadsheet or presentation (blank or from a shared template)"}, Browser,
		func(ctx context.Context, in *officeNewInput) (*itemOutput, error) {
			p := principal(ctx)
			n, err := s.office.Create(ctx, p.User, in.Body)
			if err != nil {
				return nil, err
			}
			it, err := s.item(ctx, fuser(p), n)
			return &itemOutput{Body: it}, err
		})

	register(s, huma.Operation{OperationID: "office-save", Method: http.MethodPost, Path: "/office/save", Tags: tags, DefaultStatus: 204,
		Summary: "Write an open document's changes to Files now (answers once they are there)"}, Browser,
		func(ctx context.Context, in *officeSaveInput) (*struct{}, error) {
			return nil, s.office.SaveOpen(ctx, principal(ctx).User, in.Body.File)
		})

	register(s, huma.Operation{OperationID: "office-copy", Method: http.MethodGet, Path: "/office/copies/{session}", Tags: tags,
		Summary: "The copy last made with Save Copy as in an open document, for a few minutes (a page whose event stream was down asks)"}, Browser,
		func(ctx context.Context, in *officeCopyInput) (*officeCopyOutput, error) {
			c, err := s.office.LastCopy(ctx, principal(ctx).User.ID, in.Session)
			out := &officeCopyOutput{}
			out.Body.Copy = c
			return out, err
		})

	register(s, huma.Operation{OperationID: "office-repair", Method: http.MethodPost, Path: "/office/repair", Tags: tags, DefaultStatus: 201,
		Summary: "Repair a copy of a damaged document, spreadsheet or presentation, saved beside it; the original is not changed"}, Browser,
		func(ctx context.Context, in *officeRepairInput) (*officeRepairOutput, error) {
			p := principal(ctx)
			r, err := s.office.Repair(ctx, p.User, in.Body.File)
			if err != nil {
				return nil, err
			}
			out := &officeRepairOutput{}
			out.Body.Lost, out.Body.Intact = r.Lost, r.Intact
			if r.Intact {
				return out, nil
			}
			it, err := s.item(ctx, fuser(p), r.File)
			out.Body.File = &it
			return out, err
		})

	register(s, huma.Operation{OperationID: "office-templates", Method: http.MethodGet, Path: "/office/templates", Tags: tags,
		Summary: "The shared templates offered on New"}, Browser,
		func(ctx context.Context, _ *struct{}) (*officeTemplatesOutput, error) {
			list, err := s.office.Templates(ctx)
			out := &officeTemplatesOutput{}
			out.Body.Templates = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "me-office", Method: http.MethodGet, Path: "/me/office", Tags: tags,
		Summary: "Your Office settings (secrets only as set or not)"}, Browser,
		func(ctx context.Context, _ *struct{}) (*officePersonalOutput, error) {
			out, err := s.office.OfficePersonal(ctx, principal(ctx).User.ID)
			return &officePersonalOutput{Body: out}, err
		})

	register(s, huma.Operation{OperationID: "me-office-set", Method: http.MethodPut, Path: "/me/office", Tags: tags,
		Summary: "Change your Office settings"}, Fresh,
		func(ctx context.Context, in *officePersonalInput) (*officePersonalOutput, error) {
			out, err := s.office.SetPersonal(ctx, principal(ctx).User.ID, in.Body)
			return &officePersonalOutput{Body: out}, err
		})

	// --- Public links ---------------------------------------------------

	register(s, huma.Operation{OperationID: "public-office-open", Method: http.MethodPost, Path: "/public/{token}/office/open", Tags: tags,
		Summary: "Open a document of a link in Office, read only or editable as the link allows"}, Public,
		func(ctx context.Context, in *publicOfficeInput) (*officeSessionOutput, error) {
			l, err := s.link(ctx, in.linkAuth)
			if err != nil {
				return nil, err
			}
			visitor := in.Body.Visitor
			if visitor == "" {
				visitor = newVisitorID()
			}
			item := in.Body.Path
			if item == "" {
				item = "/"
			}
			out, err := s.office.OpenForLink(ctx, l, item, visitor, in.Body.Name, in.Body.OpenRequest)
			return &officeSessionOutput{Body: out}, err
		})

	s.registerOfficeEnded()

	// --- Admins ---------------------------------------------------------

	register(s, huma.Operation{OperationID: "admin-office", Method: http.MethodGet, Path: "/admin/office", Tags: tags,
		Summary: "The Office settings and whether the engine answers"}, Admin,
		func(ctx context.Context, _ *struct{}) (*officeAdminOutput, error) {
			out, err := s.office.Admin(ctx)
			return &officeAdminOutput{Body: out}, err
		})

	register(s, huma.Operation{OperationID: "admin-office-set", Method: http.MethodPut, Path: "/admin/office", Tags: tags,
		Summary: "Change the Office settings"}, AdminFresh,
		func(ctx context.Context, in *officeAdminInput) (*officeAdminOutput, error) {
			out, err := s.office.SetAdmin(ctx, in.Body)
			if err == nil {
				s.switches.Changed(ctx)
			}
			return &officeAdminOutput{Body: out}, err
		})

	register(s, huma.Operation{OperationID: "admin-office-template-add", Method: http.MethodPost, Path: "/admin/office/templates", Tags: tags, DefaultStatus: 201,
		Summary: "Upload a shared template (.docx, .xlsx, .pptx, .odt, .ods, .odp; up to 20 MB)"}, AdminFresh,
		func(ctx context.Context, in *officeUpload) (*officeTemplateOutput, error) {
			data, err := readSmall(in.streamBody, 20<<20)
			if err != nil {
				return nil, err
			}
			t, err := s.office.AddTemplate(ctx, in.Name, data)
			return &officeTemplateOutput{Body: t}, err
		})

	register(s, huma.Operation{OperationID: "admin-office-template-delete", Method: http.MethodDelete, Path: "/admin/office/templates/{id}", Tags: tags,
		Summary: "Remove a shared template"}, AdminFresh,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.office.DeleteTemplate(ctx, in.ID)
		})

	register(s, huma.Operation{OperationID: "admin-office-fonts", Method: http.MethodGet, Path: "/admin/office/fonts", Tags: tags,
		Summary: "The extra fonts served to the editor"}, Admin,
		func(ctx context.Context, _ *struct{}) (*officeFontsOutput, error) {
			list, err := s.office.Fonts(ctx)
			out := &officeFontsOutput{}
			out.Body.Fonts = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "admin-office-font-add", Method: http.MethodPost, Path: "/admin/office/fonts", Tags: tags, DefaultStatus: 201,
		Summary: "Upload a font (.ttf, .otf, .ttc; up to 20 MB)"}, AdminFresh,
		func(ctx context.Context, in *officeUpload) (*officeFontOutput, error) {
			data, err := readSmall(in.streamBody, 20<<20)
			if err != nil {
				return nil, err
			}
			f, err := s.office.AddFont(ctx, in.Name, data)
			return &officeFontOutput{Body: f}, err
		})

	register(s, huma.Operation{OperationID: "admin-office-font-delete", Method: http.MethodDelete, Path: "/admin/office/fonts/{id}", Tags: tags,
		Summary: "Remove a font"}, AdminFresh,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.office.DeleteFont(ctx, in.ID)
		})

	// --- The assistant's gateway (the engine's /ai-proxy calls it) -------

	register(s, huma.Operation{OperationID: "office-assistant", Method: http.MethodPost, Path: "/office/ai/v1/chat/completions", Tags: tags, Responses: stream,
		Summary: "The editor's assistant: one chat completion through LiteLLM with the admins' model (engine key only)"}, Engine,
		func(ctx context.Context, in *struct{ streamBody }) (*huma.StreamResponse, error) {
			r, err := s.office.Assistant(ctx, in.body)
			if err != nil {
				return nil, err
			}
			return writeReply(r), nil
		})

	// --- Conversion to PDF's source (Hearth Office's server) --------------

	register(s, huma.Operation{OperationID: "office-convert-source", Method: http.MethodGet, Path: "/office/convert/{key}", Tags: wopiTags, Responses: stream,
		Summary: "The file a conversion to PDF, a mail merge or a comparison reads: a random key kept for minutes, from an address the WOPI settings allow"}, Public,
		func(ctx context.Context, in *struct {
			Key string `path:"key" maxLength:"64"`
		}) (*huma.StreamResponse, error) {
			if s.office == nil {
				return nil, office.ErrOff
			}
			r, err := s.office.ConvertSource(ctx, in.Key, clientOf(ctx).IP, s.librarySource)
			if err != nil {
				return nil, err
			}
			return writeReply(r), nil
		})

	// --- WOPI (the engine's server, never a browser) ---------------------

	register(s, huma.Operation{OperationID: "wopi-check-file-info", Method: http.MethodGet, Path: "/wopi/files/{id}", Tags: wopiTags, Responses: stream,
		Summary: "CheckFileInfo: the file and what this person may do"}, WOPI,
		s.wopiOp(func(ctx context.Context, a *office.Access, _ *wopiFileInput) (office.Reply, error) {
			return s.office.CheckFileInfo(ctx, a)
		}))

	register(s, huma.Operation{OperationID: "wopi-get-file", Method: http.MethodGet, Path: "/wopi/files/{id}/contents", Tags: wopiTags, Responses: stream,
		Summary: "GetFile: the file's content"}, WOPI,
		s.wopiOp(func(ctx context.Context, a *office.Access, in *wopiFileInput) (office.Reply, error) {
			return s.office.GetFile(ctx, a, in.MaxExpected)
		}))

	register(s, huma.Operation{OperationID: "wopi-put-file", Method: http.MethodPost, Path: "/wopi/files/{id}/contents", Tags: wopiTags, Responses: stream,
		Summary: "PutFile: save (a version of the old content is kept)"}, WOPI,
		s.wopiOp(func(ctx context.Context, a *office.Access, in *wopiFileInput) (office.Reply, error) {
			if in.Override != "" && in.Override != "PUT" {
				return office.Reply{Status: http.StatusNotImplemented}, nil
			}
			return s.office.PutFile(ctx, a, office.PutFileRequest{Lock: in.Lock, Body: in.body, Size: in.size, Unchanged: in.ExitSave == "true" && in.Modified != "true"})
		}))

	register(s, huma.Operation{OperationID: "wopi-file-op", Method: http.MethodPost, Path: "/wopi/files/{id}", Tags: wopiTags, Responses: stream,
		Summary: "The operations X-WOPI-Override names: LOCK, UNLOCK, REFRESH_LOCK, GET_LOCK, PUT_RELATIVE, RENAME_FILE"}, WOPI,
		s.wopiOp(func(ctx context.Context, a *office.Access, in *wopiFileInput) (office.Reply, error) {
			switch in.Override {
			case "PUT_RELATIVE":
				return s.office.PutRelative(ctx, a, office.RelativeRequest{Suggested: in.Suggested, Relative: in.Relative,
					Overwrite: in.Overwrite, Body: in.body, Size: in.size})
			case "RENAME_FILE":
				return s.office.Rename(ctx, a, in.Lock, in.Requested)
			default:
				return s.office.Locking(ctx, a, in.Override, in.Lock, in.OldLock)
			}
		}))
}

// officeBoot is the part of the first screen's data Office needs: what
// opens in it, so Files offers it without a request.
func (s *Server) officeBoot(ctx context.Context, userID int64) *office.Capabilities {
	if s.office == nil {
		return nil
	}
	c := s.office.Capabilities(ctx, userID)
	return &c
}

type proofingLanguagesOutput struct {
	Body struct {
		Languages []proofing.ProofingLanguage `json:"languages"`
	}
}

type proofingCheckInput struct {
	Body struct {
		Text     string `json:"text" maxLength:"80000" doc:"At most 20,000 characters"`
		Language string `json:"language,omitempty" maxLength:"20" doc:"A code from the languages, or auto (the default)"`
	}
}

type proofingCheckOutput struct {
	Body proofing.ProofingResult
}
