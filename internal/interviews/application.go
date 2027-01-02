package interviews

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"path"
	"strings"
	"unicode"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// An applicant's application: one PDF the organiser gives them, kept in the
// organiser's Files (Interviews/<the day>), so their quota, the virus scan
// and the backups hold for it, and read by the interviewers who meet that
// applicant through their own links.

// MaxApplication is the largest application taken.
const MaxApplication = 50 << 20

// Refusals.
var (
	ErrNotPDF   = fault.Invalid("interview_not_pdf", "The application is not a PDF")
	ErrFileSize = fault.New(413, "too_large", "The application is larger than 50 MB")
	ErrNoFile   = fault.New(404, "interview_no_file", "There is no application to read")
)

// Files is the part of Files an application needs.
type Files interface {
	Mkdir(ctx context.Context, u files.User, p string) (files.Node, error)
	FreeName(ctx context.Context, u files.User, dir, name string) (string, error)
	Write(ctx context.Context, u files.User, p string, r io.Reader, size int64, opt files.WriteOptions) (files.Node, bool, error)
	ReadEntry(ctx context.Context, u files.User, id int64, ifMatch string, offset, length int64) (io.ReadCloser, files.Done, error)
	DeleteOf(ctx context.Context, u files.User, id int64, opt files.DeleteOptions) (files.Gone, error)
}

func (s *Service) filesUser(ctx context.Context, id int64) (files.User, error) {
	u, err := s.q.GetUser(ctx, id)
	return files.User{ID: u.ID, Username: u.Username, Guest: u.Kind == "guest"}, err
}

// fitName is a title or a name made fit for a file's.
func fitName(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r):
			return -1
		case r == '/' || r == '\\':
			return '-'
		}
		return r
	}, name))
	if !files.ValidName(name + ".pdf") {
		return "Interview"
	}
	return name
}

// SetApplication gives an applicant their application, in place of the one
// they had.
func (s *Service) SetApplication(ctx context.Context, owner, id, person int64, body io.Reader) (Day, error) {
	d, err := s.q.InterviewDay(ctx, store.InterviewDayParams{ID: id, OwnerID: owner})
	if db.NotFound(err) {
		return Day{}, ErrNotFound
	}
	if err != nil {
		return Day{}, err
	}
	p, err := s.q.InterviewPerson(ctx, person)
	if db.NotFound(err) || err == nil && (p.DayID != id || p.RoomID != nil) {
		return Day{}, ErrNotFound
	}
	if err != nil {
		return Day{}, err
	}
	br := bufio.NewReader(body)
	if head, _ := br.Peek(5); !bytes.Equal(head, []byte("%PDF-")) {
		return Day{}, ErrNotPDF
	}
	u, err := s.filesUser(ctx, owner)
	if err != nil {
		return Day{}, err
	}
	dir := "/Interviews"
	for _, name := range []string{"", fitName(d.Title)} {
		dir = path.Join(dir, name)
		if _, err := s.d.Files.Mkdir(ctx, u, dir); err != nil && !errors.Is(err, files.ErrExists) {
			return Day{}, err
		}
	}
	name, err := s.d.Files.FreeName(ctx, u, dir, fitName(p.Name)+".pdf")
	if err != nil {
		return Day{}, err
	}
	n, _, err := s.d.Files.Write(ctx, u, path.Join(dir, name), br, -1, files.WriteOptions{IfNoneMatch: "*"})
	if err != nil {
		return Day{}, err
	}
	out, err := s.putFile(ctx, owner, id, person, &n.ID)
	if err != nil {
		s.trash(ctx, owner, n.ID)
	}
	return out, err
}

// DropApplication takes an applicant's application away.
func (s *Service) DropApplication(ctx context.Context, owner, id, person int64) (Day, error) {
	return s.putFile(ctx, owner, id, person, nil)
}

func (s *Service) putFile(ctx context.Context, owner, id, person int64, file *int64) (Day, error) {
	return s.change(ctx, owner, id, func(q *store.Queries, w whole) error {
		if p, ok := find(w.people, func(p store.InterviewPerson) bool { return p.ID == person }); !ok || p.RoomID != nil {
			return ErrNotFound
		}
		return q.InterviewPersonFile(ctx, store.InterviewPersonFileParams{ID: person, FileID: file})
	})
}

// forgotten puts in the organiser's trash the applications nobody has any
// more. Somebody who went to another day of a season has theirs still.
func (s *Service) forgotten(ctx context.Context, owner int64, before, after []store.InterviewPerson) {
	ctx = context.WithoutCancel(ctx) // the change is stored
	still := map[int64]bool{}
	for _, p := range after {
		if p.FileID != nil {
			still[*p.FileID] = true
		}
	}
	for _, p := range before {
		if p.FileID == nil || still[*p.FileID] {
			continue
		}
		if used, err := s.q.InterviewFileUsed(ctx, p.FileID); err == nil && !used {
			s.trash(ctx, owner, *p.FileID)
		}
	}
}

func (s *Service) trash(ctx context.Context, owner, file int64) {
	ctx = context.WithoutCancel(ctx)
	u, err := s.filesUser(ctx, owner)
	if err == nil {
		_, err = s.d.Files.DeleteOf(ctx, u, file, files.DeleteOptions{})
	}
	if err != nil && !errors.Is(err, files.ErrNotFound) {
		s.d.Log.WarnContext(ctx, "interviews: an application was left in Files", "err", err)
	}
}

// Application opens an applicant's application for an interviewer who meets
// them, or has a sheet on them, and gives its size.
func (s *Service) Application(ctx context.Context, token string, applicant int64) (io.ReadCloser, int64, error) {
	r, err := s.byLink(ctx, token)
	if err != nil {
		return nil, 0, err
	}
	w, err := readWhole(ctx, s.q, r.InterviewDay)
	if err != nil {
		return nil, 0, err
	}
	all, err := s.q.InterviewSheets(ctx, w.day.ID)
	if err != nil {
		return nil, 0, err
	}
	me, a, err := scorer(w, all, r.InterviewPerson, applicant)
	if err != nil {
		return nil, 0, err
	}
	if !w.getsFile(me, a) {
		return nil, 0, ErrNoFile
	}
	u, err := s.filesUser(ctx, w.day.OwnerID)
	if err != nil {
		return nil, 0, err
	}
	body, done, err := s.d.Files.ReadEntry(ctx, u, *a.FileID, "", 0, -1)
	if errors.Is(err, files.ErrNotFound) {
		return nil, 0, ErrNoFile
	}
	if err != nil {
		return nil, 0, err
	}
	return body, done.Node.Size, nil
}
