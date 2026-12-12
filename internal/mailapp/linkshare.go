package mailapp

import (
	"context"
	"errors"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/shares"
)

// Links to Hearth files in a message (an internal link, /files/id/<id>,
// pasted into the text): before Send the composer asks which recipients
// are people on this Hearth who cannot open the file, and offers to share
// it with them, as Gmail does for Drive links. The share is an ordinary
// one made through internal/shares, so it shows in the file's sharing
// panel and is withdrawn there. Share links (/s/...) need nothing: anyone
// with them can open them.
//
// Only files the sender may share are offered; a file they cannot reach
// or may not share on is left out, as there is nothing they could do.

// Bounds of one question: a message with more links or recipients than
// this is not a case the prompt is for, and refusing keeps each question
// a handful of indexed reads.
const (
	maxLinkedFiles = 20
	maxRecipients  = 100
)

// LinkedFile is a file a message links to that some recipients on
// Hearth cannot open.
type LinkedFile struct {
	ID     int64        `json:"id"`
	Name   string       `json:"name"`
	IsDir  bool         `json:"isDir"`
	People []LinkPerson `json:"people"`
}

// LinkPerson is one such recipient.
type LinkPerson struct {
	Email string `json:"email"`
	Name  string `json:"name"`
}

// person is a recipient found on this Hearth.
type person struct {
	email string
	user  files.User
	name  string
}

// hearthPeople are the recipients who are members of this Hearth, found
// by the one rule for whose mailbox an address is (owner.go: an assigned
// mailbox, a native one, the account's address; never a guest or a
// disabled account), the sender left out. One indexed lookup each: the
// prompt asks about a message's recipients, at most maxRecipients.
func (s *Service) hearthPeople(ctx context.Context, u User, recipients []string) ([]person, error) {
	if len(recipients) > maxRecipients {
		return nil, fault.New(400, "too_many", "Too many recipients")
	}
	var out []person
	seen := map[int64]bool{u.ID: true}
	for _, r := range recipients {
		owner, addr, ok, err := s.MailboxOwner(ctx, r)
		if err != nil {
			return nil, err
		}
		if !ok || seen[owner.ID] {
			continue
		}
		seen[owner.ID] = true
		name := owner.Name
		if name == "" {
			name = owner.Username
		}
		out = append(out, person{email: addr, name: name, user: owner.files()})
	}
	return out, nil
}

// shareable is a linked file as the sender reaches it, when they may
// share it; ok false otherwise.
func (s *Service) shareable(ctx context.Context, u User, id int64) (files.Node, bool, error) {
	p, _, err := s.files.PathOfID(ctx, u.files(), id)
	if errors.Is(err, files.ErrNotFound) {
		return files.Node{}, false, nil
	}
	if err != nil {
		return files.Node{}, false, err
	}
	n, err := s.files.Stat(ctx, u.files(), p)
	if err != nil {
		return files.Node{}, false, err
	}
	return n, n.Perm.Has(files.PermShare), nil
}

// missing are the people who cannot open entry id.
func (s *Service) missing(ctx context.Context, id int64, people []person) ([]person, error) {
	var out []person
	for _, p := range people {
		_, err := s.files.RightsOf(ctx, p.user, id)
		if errors.Is(err, files.ErrNotFound) {
			out = append(out, p)
			continue
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// LinkAccess answers the composer's question before Send: of these
// linked files, which can some of these recipients on Hearth not open.
// Files everyone can open are left out of the answer.
func (s *Service) LinkAccess(ctx context.Context, u User, ids []int64, recipients []string) ([]LinkedFile, error) {
	if len(ids) > maxLinkedFiles {
		return nil, fault.New(400, "too_many", "Too many linked files")
	}
	out := []LinkedFile{}
	people, err := s.hearthPeople(ctx, u, recipients)
	if err != nil || len(people) == 0 {
		return out, err
	}
	seen := map[int64]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		n, ok, err := s.shareable(ctx, u, id)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		miss, err := s.missing(ctx, id, people)
		if err != nil {
			return nil, err
		}
		if len(miss) == 0 {
			continue
		}
		f := LinkedFile{ID: id, Name: n.Name, IsDir: n.IsDir}
		for _, p := range miss {
			f.People = append(f.People, LinkPerson{Email: p.email, Name: p.name})
		}
		out = append(out, f)
	}
	return out, nil
}

// ShareLinked shares a linked file with the recipients on Hearth who
// cannot open it yet: view, or edit when asked. It returns how many
// shares were made; someone who can open it by now is skipped.
func (s *Service) ShareLinked(ctx context.Context, u User, id int64, recipients []string, edit bool) (int, error) {
	n, ok, err := s.shareable(ctx, u, id)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, shares.ErrNoShare
	}
	people, err := s.hearthPeople(ctx, u, recipients)
	if err != nil {
		return 0, err
	}
	miss, err := s.missing(ctx, id, people)
	if err != nil {
		return 0, err
	}
	perm := files.PermRead
	if edit {
		// Files drop create and delete (shares.capPerm): editing a file is
		// changing it; in a folder it is adding and removing too.
		perm |= files.PermUpdate | files.PermCreate | files.PermDelete
	}
	made := 0
	for _, p := range miss {
		_, err := s.shares.Create(ctx, u.files(), shares.Request{Path: n.Path, Type: shares.TypeUser, WithID: p.user.ID, Permissions: &perm})
		if errors.Is(err, shares.ErrDuplicate) {
			continue
		}
		if err != nil {
			return made, err
		}
		made++
	}
	return made, nil
}
