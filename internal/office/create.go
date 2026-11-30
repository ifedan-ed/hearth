package office

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path"
	"strings"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/officegen"
)

// New documents start from a blank file (internal/officegen's, whose
// blank/NOTICE says where they come from) in the admins' default format, or from one of the
// shared templates the admins upload (office_templates; the files in the
// primary store at office/templates/<id>). Either way the new file is an
// ordinary write through internal/files, made before the editor opens.

// Kinds of new documents, and their extension per format.
var kindExt = map[string]map[string]string{
	"document":     {"ooxml": "docx", "odf": "odt"},
	"spreadsheet":  {"ooxml": "xlsx", "odf": "ods"},
	"presentation": {"ooxml": "pptx", "odf": "odp"},
}

// kindOfExt is the kind of document an extension holds, for templates.
func kindOfExt(ext string) string {
	for kind, exts := range kindExt {
		for _, e := range exts {
			if e == ext {
				return kind
			}
		}
	}
	return ""
}

// maxTemplate bounds a template or font upload.
const maxTemplate = 20 << 20

// NewDocument is a request for a new document.
type NewDocument struct {
	// Folder it goes in, in the person's tree.
	Folder string `json:"folder" maxLength:"4096"`
	Kind   string `json:"kind" enum:"document,spreadsheet,presentation"`
	// Name without or with its extension; the extension is set from the
	// format or template.
	Name string `json:"name" minLength:"1" maxLength:"240"`
	// TemplateID is a shared template's id; 0 starts blank.
	TemplateID int64 `json:"templateId,omitempty"`
}

// Template is a shared template as offered on "New".
type Template struct {
	ID   int64  `json:"id"`
	Kind string `json:"kind" enum:"document,spreadsheet,presentation"`
	Name string `json:"name"`
	Ext  string `json:"ext"`
	Size int64  `json:"size"`
}

func templateOf(r store.OfficeTemplate) Template {
	return Template{ID: r.ID, Kind: r.Kind, Name: r.Name, Ext: r.Ext, Size: r.Size}
}

func templateKey(id int64) string { return "office/templates/" + itoa(id) }

// Templates lists the shared templates.
func (s *Service) Templates(ctx context.Context) ([]Template, error) {
	rows, err := s.q.ListOfficeTemplates(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Template, 0, len(rows))
	for _, r := range rows {
		out = append(out, templateOf(r))
	}
	return out, nil
}

// AddTemplate stores an uploaded template; its kind follows from its
// extension.
func (s *Service) AddTemplate(ctx context.Context, name string, body []byte) (Template, error) {
	name = strings.TrimSpace(path.Base("/" + name))
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	kind := kindOfExt(ext)
	if kind == "" || !validName(name) {
		return Template{}, fault.Invalid("bad_template", "A template is a .docx, .xlsx, .pptx, .odt, .ods or .odp file")
	}
	if len(body) == 0 || len(body) > maxTemplate {
		return Template{}, fault.Invalid("bad_template", "A template is at most 20 MB")
	}
	if !looksLikeZip(body) {
		return Template{}, fault.Invalid("bad_template", "That file is not an office document")
	}
	row, err := s.q.AddOfficeTemplate(ctx, store.AddOfficeTemplateParams{Kind: kind, Name: strings.TrimSuffix(name, path.Ext(name)), Ext: ext, Size: int64(len(body))})
	if err != nil {
		return Template{}, err
	}
	if err := s.storeBlob(ctx, templateKey(row.ID), body); err != nil {
		_ = s.q.DeleteOfficeTemplate(ctx, row.ID)
		return Template{}, err
	}
	return templateOf(row), nil
}

// storeBlob keeps an admin's upload (a template, a font) in the primary
// store, outside everyone's files.
func (s *Service) storeBlob(ctx context.Context, key string, body []byte) error {
	if err := s.files.Primary().MakeDir(ctx, path.Dir(key)); err != nil {
		return err
	}
	_, err := s.files.Primary().Write(ctx, key, bytes.NewReader(body), int64(len(body)))
	return err
}

// looksLikeZip: every format a template may have is a zip (OOXML, ODF).
func looksLikeZip(b []byte) bool { return len(b) > 4 && string(b[:4]) == "PK\x03\x04" }

// DeleteTemplate removes a shared template.
func (s *Service) DeleteTemplate(ctx context.Context, id int64) error {
	if _, err := s.q.GetOfficeTemplate(ctx, id); errors.Is(err, pgx.ErrNoRows) {
		return files.ErrNotFound
	} else if err != nil {
		return err
	}
	if err := s.q.DeleteOfficeTemplate(ctx, id); err != nil {
		return err
	}
	_ = s.files.Primary().Remove(ctx, templateKey(id))
	return nil
}

// Create makes a new document for a person and returns it; the web app
// then opens it in the editor.
func (s *Service) Create(ctx context.Context, person store.User, in NewDocument) (files.Node, error) {
	set, err := s.current(ctx)
	if err != nil {
		return files.Node{}, err
	}
	if !set.Enabled {
		return files.Node{}, ErrOff
	}
	if ok, err := s.mayUse(ctx, set, person.ID); err != nil || !ok {
		if err == nil {
			err = ErrNotAllowed
		}
		return files.Node{}, err
	}
	exts, ok := kindExt[in.Kind]
	if !ok {
		return files.Node{}, fault.Invalid("bad_kind", "A new document is a document, spreadsheet or presentation")
	}
	ext := exts[set.DefaultFormat]
	var body io.ReadCloser
	if in.TemplateID != 0 {
		t, err := s.q.GetOfficeTemplate(ctx, in.TemplateID)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && t.Kind != in.Kind {
			return files.Node{}, fault.Invalid("bad_template", "That template does not exist")
		}
		if err != nil {
			return files.Node{}, err
		}
		ext = t.Ext
		if body, err = s.files.Primary().Read(ctx, templateKey(t.ID), 0, -1); err != nil {
			return files.Node{}, err
		}
	} else {
		f, err := officegen.Blank(ext)
		if err != nil {
			return files.Node{}, err
		}
		body = f
	}
	defer body.Close()
	if !contains(set.Extensions, ext) {
		return files.Node{}, ErrFileType
	}
	name := strings.TrimSpace(in.Name)
	if e := path.Ext(name); strings.EqualFold(e, "."+ext) {
		name = strings.TrimSuffix(name, e)
	}
	name += "." + ext
	if !validName(name) {
		return files.Node{}, ErrBadName
	}
	folder, err := files.CleanUserPath(in.Folder)
	if err != nil {
		return files.Node{}, err
	}
	u := files.User{ID: person.ID, Username: person.Username, Guest: person.Kind == "guest"}
	a := &Access{User: u}
	if name, err = s.files.FreeName(ctx, a.User, folder, name); err != nil {
		return files.Node{}, err
	}
	n, _, err := s.files.Write(ctx, u, path.Join(folder, name), body, -1, files.WriteOptions{IfNoneMatch: "*"})
	return n, err
}
