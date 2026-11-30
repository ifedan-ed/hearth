package photos

import (
	"encoding/binary"
	"errors"
)

// The prepared spine's bytes (photo_spines.data): small, so a hundred
// thousand photos are a few hundred kilobytes in one row.
//
//	uvarint n, uvarint days
//	n x zigzag varint: each id less the one before
//	days x (zigzag varint day less the one before, uvarint count)
//	n bytes: shapes
//
// Ids in time order are not in id order, but neighbours are close (photos
// arrive in batches), so the differences are short.

var errSpineData = errors.New("photos: prepared spine unreadable")

func encodeSpine(sp *spine) []byte {
	out := make([]byte, 0, len(sp.ids)*3+len(sp.days)*4+16)
	out = binary.AppendUvarint(out, uint64(len(sp.ids)))
	out = binary.AppendUvarint(out, uint64(len(sp.days)))
	var prev int64
	for _, id := range sp.ids {
		out = binary.AppendVarint(out, id-prev)
		prev = id
	}
	var pd int32
	for i, d := range sp.days {
		out = binary.AppendVarint(out, int64(d-pd))
		out = binary.AppendUvarint(out, uint64(sp.counts[i]))
		pd = d
	}
	return append(out, sp.shapes...)
}

func decodeSpine(b []byte, version int64) (*spine, error) {
	next := func() (uint64, bool) {
		v, n := binary.Uvarint(b)
		if n <= 0 {
			return 0, false
		}
		b = b[n:]
		return v, true
	}
	nextSigned := func() (int64, bool) {
		v, n := binary.Varint(b)
		if n <= 0 {
			return 0, false
		}
		b = b[n:]
		return v, true
	}
	n, ok1 := next()
	nd, ok2 := next()
	if !ok1 || !ok2 || n > 1<<26 || nd > n {
		return nil, errSpineData
	}
	sp := &spine{version: version, ids: make([]int64, n), days: make([]int32, nd), counts: make([]int32, nd)}
	var prev int64
	for i := range sp.ids {
		d, ok := nextSigned()
		if !ok {
			return nil, errSpineData
		}
		prev += d
		sp.ids[i] = prev
	}
	var pd int64
	for i := range sp.days {
		d, ok := nextSigned()
		c, ok2 := next()
		if !ok || !ok2 {
			return nil, errSpineData
		}
		pd += d
		sp.days[i], sp.counts[i] = int32(pd), int32(c)
	}
	if uint64(len(b)) != n {
		return nil, errSpineData
	}
	sp.shapes = append([]byte(nil), b...)
	return sp, nil
}
