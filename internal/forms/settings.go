package forms

import (
	"context"
	"slices"
	"strings"
	"time"

	"hearth/internal/acl"
	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/publink"
)

// How a form takes answers (Can manage): its state, who may answer, its
// dates and limit, one answer each, changing one's answer, the mail of
// each answer and the thank-you. Who may answer decides the public link:
// a form anyone may answer has one (publink, judged by the maker's
// sharing policy when made and at every opening), any other has none.

// check refuses settings that do not fit together.
func (st *Settings) check() error {
	if !slices.Contains([]string{StateDraft, StateOpen, StateClosed}, st.State) {
		return bad("form_state", "Unknown state")
	}
	if !slices.Contains([]string{AudienceAnyone, AudienceSignedIn, AudiencePeople}, st.Audience) {
		return bad("form_audience", "Unknown audience")
	}
	if st.OpensAt != nil && st.ClosesAt != nil && !st.ClosesAt.After(*st.OpensAt) {
		return bad("form_dates", "The form must close after it opens")
	}
	if st.MaxAnswers < 0 || st.MaxAnswers > 1000000 {
		return bad("form_limit", "The most answers is 1 to 1,000,000")
	}
	if st.Audience == AudienceAnyone && (st.OneEach || st.AllowEdit) {
		// Nothing names a stranger's answer: there is no "each" to count
		// and nobody to let back in.
		return bad("form_signed_in", "One answer each and changing answers need people to sign in")
	}
	if st.ShowScore == "" {
		st.ShowScore = ShowNow
	}
	if !slices.Contains([]string{ShowNow, ShowReview, ShowNever}, st.ShowScore) {
		return bad("form_show_score", "Unknown time to show the score")
	}
	st.Thanks = strings.TrimSpace(st.Thanks)
	if len([]rune(st.Thanks)) > 2000 {
		return bad("form_thanks", "The thank-you is too long")
	}
	return nil
}

// SaveSettings keeps how a form takes answers (Can manage). Choosing
// "anyone" makes the form's public link, under its maker's sharing
// policy (refused when the organisation allows no public links);
// choosing another audience takes the link away. Who may answer is
// audited when it changes.
func (s *Service) SaveSettings(ctx context.Context, actor Actor, id int64, st Settings) (Form, error) {
	if err := st.check(); err != nil {
		return Form{}, err
	}
	var out Form
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		f, lv, err := s.manage(ctx, q, actor, id, acl.Full)
		if err != nil {
			return err
		}
		// As it is now: another save may have changed the audience since.
		if f.Form, err = q.LockForm(ctx, id); err != nil {
			return err
		}
		was := f.Form.Audience
		if was != st.Audience {
			if was == AudienceAnyone {
				if err := s.d.Links.DeleteAllOf(ctx, q, publink.KindForm, id); err != nil {
					return err
				}
			}
			if st.Audience == AudienceAnyone {
				if _, err := s.d.Links.CreateWithToken(ctx, q, publink.KindForm, id, actor.ID, f.Form.Token, "", nil); err != nil {
					return err
				}
			}
			if st.Audience == AudiencePeople && f.Form.AnswerScopeID == nil {
				scope, err := acl.NewScope(ctx, q, nil)
				if err != nil {
					return err
				}
				if err := q.SetFormAnswerScope(ctx, store.SetFormAnswerScopeParams{ID: id, AnswerScopeID: &scope}); err != nil {
					return err
				}
				f.Form.AnswerScopeID = &scope
			}
			if err := audit.Record(ctx, q, audit.Actor{ID: actor.ID, Name: actor.Name}, AuditAudience, target(f.Form),
				map[string]any{"from": was, "to": st.Audience}); err != nil {
				return err
			}
		}
		var max *int32
		if st.MaxAnswers > 0 {
			m := int32(st.MaxAnswers)
			max = &m
		}
		if err := q.SaveFormSettings(ctx, store.SaveFormSettingsParams{ID: id, State: st.State, Audience: st.Audience, OpensAt: st.OpensAt,
			ClosesAt: st.ClosesAt, MaxAnswers: max, OneEach: st.OneEach, AllowEdit: st.AllowEdit, NotifyMail: st.NotifyMail,
			Thanks: st.Thanks, Quiz: st.Quiz, ShowScore: st.ShowScore}); err != nil {
			return err
		}
		f.Form.State, f.Form.Audience, f.Form.OpensAt, f.Form.ClosesAt, f.Form.MaxAnswers = st.State, st.Audience, st.OpensAt, st.ClosesAt, max
		f.Form.OneEach, f.Form.AllowEdit, f.Form.NotifyMail, f.Form.Thanks, f.Form.ModifiedAt = st.OneEach, st.AllowEdit, st.NotifyMail, st.Thanks, time.Now()
		f.Form.Quiz, f.Form.ShowScore = st.Quiz, st.ShowScore
		out, err = s.out(f.Form, f.RowCount, lv)
		return err
	})
	return out, err
}

// People are who may answer a form whose audience is chosen people:
// people, teams and teams' owners (Can manage).
func (s *Service) People(ctx context.Context, actor Actor, id int64) ([]acl.Grant, error) {
	q := store.New(s.d.Pool)
	f, _, err := s.manage(ctx, q, actor, id, acl.Full)
	if err != nil {
		return nil, err
	}
	if f.Form.AnswerScopeID == nil {
		return []acl.Grant{}, nil
	}
	return acl.Grants(ctx, q, *f.Form.AnswerScopeID)
}

// SetPeople replaces who may answer (Can manage), each grant meaning
// "may answer"; audited. The audience must be chosen people first. before
// is the list the manager was shown (nil: not said): what others changed
// since stays (acl.Merged).
func (s *Service) SetPeople(ctx context.Context, actor Actor, id int64, before, grants []acl.Grant) ([]acl.Grant, error) {
	var out []acl.Grant
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		f, _, err := s.manage(ctx, q, actor, id, acl.Full)
		if err != nil {
			return err
		}
		if f.Form.Audience != AudiencePeople || f.Form.AnswerScopeID == nil {
			return bad("form_audience", "Choose who can answer first")
		}
		if grants, err = acl.Merged(ctx, q, *f.Form.AnswerScopeID, before, grants); err != nil {
			return err
		}
		if err := acl.SetReaders(ctx, q, *f.Form.AnswerScopeID, grants); err != nil {
			return err
		}
		if out, err = acl.Grants(ctx, q, *f.Form.AnswerScopeID); err != nil {
			return err
		}
		who := make([]string, len(out))
		for i, g := range out {
			who[i] = g.Kind
		}
		// The kinds and count only: the audit log names no one by a grant.
		return audit.Record(ctx, q, audit.Actor{ID: actor.ID, Name: actor.Name}, AuditPeople, target(f.Form),
			map[string]any{"grants": len(out), "kinds": who})
	})
	return out, err
}
