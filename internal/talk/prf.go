package talk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
)

// Passkeys with PRF (the plan's step T5): a passkey that gives the PRF
// extension's secret at sign-in opens the person's unlock key on the
// device through its own wrap (HRTU kind 1, docs/talk-format.md), so
// that sign-in never needs the sealed copy. The wrap is made by the
// person's device the first time it holds both the unlock key and that
// passkey's secret; the server only checks its layout and that it names
// one of the person's passkeys. A passkey that gives no secret simply
// never gets one: nothing is trusted from a browser's claim.

// unlockWrapLen is a PRF wrap's length.
const unlockWrapLen = 6 + 32 + 12 + 48

// PrfWrap is one passkey's way in, by the SHA-256 of its credential id.
type PrfWrap struct {
	CredHash string `json:"credHash"`
	Wrap     []byte `json:"wrap"`
}

// Keys is what a device opens the person's messages with, short of the
// unlock key itself: their sealed identities and their PRF wraps.
type Keys struct {
	Identities []Identity `json:"identities"`
	Wraps      []PrfWrap  `json:"wraps"`
	Tag        string     `json:"tag"`
}

func credHash(id []byte) string {
	h := sha256.Sum256(id)
	return hex.EncodeToString(h[:])
}

// KeysOf gives the sealed identities and the PRF wraps (nothing that
// opens anything without a passkey's secret).
func (s *Service) KeysOf(ctx context.Context, p Person) (Keys, error) {
	ids, err := s.identities(ctx, p.ID)
	if err != nil {
		return Keys{}, err
	}
	if len(ids) == 0 {
		return Keys{}, ErrNoKeys
	}
	rows, err := store.New(s.d.Pool).TalkPasskeyWraps(ctx, p.ID)
	if err != nil {
		return Keys{}, err
	}
	out := Keys{Identities: ids, Wraps: []PrfWrap{}, Tag: DeviceTag(p.Session)}
	for _, r := range rows {
		if r.Wrap != nil {
			out.Wraps = append(out.Wraps, PrfWrap{CredHash: credHash(r.CredentialID), Wrap: r.Wrap})
		}
	}
	return out, nil
}

// PutPrfWrap keeps a passkey's PRF wrap, made by the person's device.
func (s *Service) PutPrfWrap(ctx context.Context, p Person, w PrfWrap) error {
	if len(w.Wrap) != unlockWrapLen || string(w.Wrap[:4]) != "HRTU" || w.Wrap[4] != 1 || w.Wrap[5] != 1 ||
		hex.EncodeToString(w.Wrap[6:38]) != w.CredHash {
		return ErrBadKeys
	}
	return db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if _, err := q.TalkAccount(ctx, p.ID); err != nil {
			return orNoKeys(err)
		}
		rows, err := q.TalkPasskeyWraps(ctx, p.ID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if credHash(r.CredentialID) == w.CredHash {
				if err := q.TalkPutUnlockWrap(ctx, store.TalkPutUnlockWrapParams{PasskeyID: r.ID, UserID: p.ID, Wrap: w.Wrap}); err != nil {
					return err
				}
				return audit.Record(ctx, q, audit.Actor{ID: p.ID, Name: p.Username}, audit.TalkPasskeyWrap, audit.UserTarget(p.ID, p.Username), nil)
			}
		}
		return ErrBadKeys
	})
}

func orNoKeys(err error) error {
	if db.NotFound(err) {
		return ErrNoKeys
	}
	return err
}
