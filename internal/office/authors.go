package office

import (
	"context"
	"strconv"

	"hearth/internal/kv"
)

// Who is editing a document together. The engine saves everyone's changes
// at once, as one of them; a space's library under content approval must
// know the others, or a document an editor changed would count as approved
// because the owner happened to save it (files.WithAuthors). Kept per file
// in Valkey, by when each opened it for editing, until the engine lets the
// file go (its last editor left).

// authorsGrace: an open this recent stays when the lock is released, as
// its editor may still be loading.
const authorsGrace = 60 // seconds

func authorsKey(fileID int64) string { return kv.Prefix + "office:authors:" + itoa(fileID) }

// joinAuthors records that a opened its document for editing. Only files
// outside one's own need it: nothing else asks who changed them.
func (s *Service) joinAuthors(ctx context.Context, a *Access) error {
	if !a.Node.Foreign {
		return nil
	}
	who := int64(0) // a link's visitor has no account
	if a.Person != nil {
		who = a.Person.ID
	}
	k := authorsKey(a.Node.ID)
	if err := s.kv.Do(ctx, s.kv.B().Zadd().Key(k).ScoreMember().ScoreMember(float64(s.now().Unix()), itoa(who)).Build()).Error(); err != nil {
		return err
	}
	return s.kv.Do(ctx, s.kv.B().Expire().Key(k).Seconds(int64(tokenMax.Seconds())).Build()).Error()
}

// authors are the people who opened the document for editing since it was
// last let go.
func (s *Service) authors(ctx context.Context, a *Access) ([]int64, error) {
	if !a.Node.Foreign {
		return nil, nil
	}
	list, err := s.kv.Do(ctx, s.kv.B().Zrange().Key(authorsKey(a.Node.ID)).Min("0").Max("-1").Build()).AsStrSlice()
	if err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(list))
	for _, v := range list {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			out = append(out, id)
		}
	}
	return out, nil
}

// leaveAuthors forgets them once the engine let the file go.
func (s *Service) leaveAuthors(ctx context.Context, a *Access) error {
	if !a.Node.Foreign {
		return nil
	}
	until := strconv.FormatInt(s.now().Unix()-authorsGrace, 10)
	return s.kv.Do(ctx, s.kv.B().Zremrangebyscore().Key(authorsKey(a.Node.ID)).Min("-inf").Max(until).Build()).Error()
}
