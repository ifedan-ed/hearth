package office

import (
	"context"
	"path"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/fault"
	"hearth/internal/files"
)

// A file from the person's own Files for a document that is open in the
// editor: the list of a mail merge, or a document to compare with. Hearth's
// page asks for it when the person has chosen one, and the engine fetches
// it as it fetches a conversion's source (convert.go): from an address with
// a random key that names the person and the file, is read as that person
// and ends by itself after convertSourceTTL. The address is signed with the
// engine's JWT secret, so the browser it passes through cannot send the
// engine anywhere else with it.

// sourceExts are the kinds the editor asks for, and the files offered for
// each (the web's picker shows the same: screens/office/FromHearth.tsx).
var sourceExts = map[string]map[string]bool{
	"spreadsheet": {"xlsx": true, "xls": true, "ods": true, "csv": true},
	"document":    {"docx": true, "doc": true, "odt": true, "rtf": true},
}

var (
	errSourceKind = fault.Invalid("not_this_kind", "This file cannot be used here")
	// errSourceSealed refuses a file the server cannot read.
	errSourceSealed = fault.Invalid("sealed_file", "This file is in an end-to-end encrypted folder, so the editor cannot read it")
)

// OfficeSource is where the engine fetches a chosen file.
type OfficeSource struct {
	URL      string `json:"url" doc:"The address the engine fetches the file at, for a few minutes"`
	FileType string `json:"fileType" doc:"The file's type, as its extension"`
	Token    string `json:"token" doc:"The address and type, signed for the engine"`
}

// givesSources says whether the engine can be given files: it takes an
// address only when it is signed.
func (s *Service) givesSources() bool { return len(s.jwtSecret) > 0 }

// SourceFor is the file n, which u may read, for the open editor; kind is
// what the editor asked for (sourceExts).
func (s *Service) SourceFor(ctx context.Context, u files.User, n files.Node, kind string) (OfficeSource, error) {
	set, err := s.current(ctx)
	if err != nil {
		return OfficeSource{}, err
	}
	if err := set.ready(); err != nil {
		return OfficeSource{}, err
	}
	if ok, err := s.mayUse(ctx, set, u.ID); err != nil {
		return OfficeSource{}, err
	} else if !ok || u.Guest || !s.givesSources() {
		return OfficeSource{}, ErrNotAllowed
	}
	if s.files.EndToEnd(ctx, u, n.Path) {
		return OfficeSource{}, errSourceSealed
	}
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(n.Name), "."))
	if n.IsDir || !sourceExts[kind][ext] {
		return OfficeSource{}, errSourceKind
	}
	key, err := s.keepSource(ctx, convertSource{UserID: u.ID, Username: u.Username, FileID: n.ID})
	if err != nil {
		return OfficeSource{}, err
	}
	out := OfficeSource{URL: sourceURL(set, key), FileType: ext}
	out.Token, err = jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"url": out.URL, "fileType": ext, "exp": time.Now().Add(convertSourceTTL).Unix(),
	}).SignedString(s.jwtSecret)
	return out, err
}
