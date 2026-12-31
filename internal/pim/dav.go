package pim

// What the CalDAV and CardDAV server needs beyond the rest of the store:
// listings without the text (a PROPFIND Depth 1 of a large calendar reads
// only addresses and etags) and free/busy of one calendar.

import (
	"context"
	"time"
)

// ObjectHeads lists a collection's resources without their text (Data is
// empty): address, etag, component, size, times.
func (s *Service) ObjectHeads(ctx context.Context, u User, coll Collection) ([]Object, error) {
	if coll.Access < AccessRead {
		return nil, ErrNotFound
	}
	rows, err := s.q.ListObjectMeta(ctx, coll.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Object, len(rows))
	for i, r := range rows {
		out[i] = Object{ID: r.ID, CollectionID: coll.ID, URI: r.Uri, UID: r.Uid, ETag: r.Etag, Component: r.Component, Size: r.Size, Modified: r.ModifiedAt}
	}
	return out, nil
}

// CollectionBusy is free/busy of one calendar (CalDAV free-busy-query,
// RFC 4791 7.10), told the same way as FreeBusy: busy periods only.
func (s *Service) CollectionBusy(ctx context.Context, u User, coll Collection, from, to time.Time) ([]Busy, error) {
	found, err := s.InRange(ctx, u, coll, CompEvent, from, to)
	if err != nil {
		return nil, err
	}
	var busy []Busy
	for _, f := range found {
		for _, oc := range f.Occurrences {
			typ := busyType(oc.Component, User{})
			if typ == "" || oc.Start.IsZero() {
				continue
			}
			st, en := oc.Start, oc.End
			if st.Before(from) {
				st = from
			}
			if en.After(to) {
				en = to
			}
			if en.After(st) {
				busy = append(busy, Busy{Start: st.UTC(), End: en.UTC(), Type: typ})
			}
		}
	}
	return mergeBusy(busy), nil
}
