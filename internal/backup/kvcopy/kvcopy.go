// Package kvcopy copies Hearth's Valkey database into one stream and back:
// the Valkey part of a backup (internal/backup). Valkey holds the sign-in
// sessions (so a restored server keeps people signed in), the counts of
// wrong tries and the shared caches.
//
// Hearth cannot read Valkey's own files (they are in another container,
// and on Kubernetes on another machine), so it copies through the protocol:
// SCAN walks every key, DUMP gives each one's value in Valkey's own
// serialisation (any type), PEXPIRETIME the moment it expires; RESTORE
// puts it back with that same moment (ABSTTL), so a session restored a
// day later expires when it would have, and one already expired is left
// out. Keys are read in pipelined batches, so a database of a
// hundred thousand keys is a few hundred round trips.
//
// The copy is not one instant (Valkey has no snapshot to read through the
// protocol): a key changed during the walk is copied as it was when it was
// read. For sessions and caches that is what matters; nothing in Valkey is
// the only record of anything that must agree with the database.
package kvcopy

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/valkey-io/valkey-go"
)

const (
	magic = "HEARTHKV1\n"
	// batch is how many keys one SCAN step asks for and one pipeline
	// dumps.
	batch = 500
	// maxField bounds one key or value read back, so a damaged length
	// cannot make the reader allocate without end (Valkey's own limit
	// for a string is 512 MB).
	maxField = 512 << 20
)

// Summary is what a copy held.
type Summary struct {
	Keys  int64 `json:"keys"`
	Bytes int64 `json:"bytes"`
	// Expired: keys a load left out because their time had run out.
	Expired int64 `json:"expired,omitempty"`
}

// Dump writes every key of the client's database to w.
func Dump(ctx context.Context, c valkey.Client, w io.Writer) (Summary, error) {
	bw := bufio.NewWriterSize(w, 256<<10)
	if _, err := bw.WriteString(magic); err != nil {
		return Summary{}, err
	}
	var sum Summary
	var cursor uint64
	for {
		res, err := c.Do(ctx, c.B().Scan().Cursor(cursor).Count(batch).Build()).AsScanEntry()
		if err != nil {
			return sum, fmt.Errorf("kvcopy: scan: %w", err)
		}
		if err := dumpKeys(ctx, c, bw, res.Elements, &sum); err != nil {
			return sum, err
		}
		cursor = res.Cursor
		if cursor == 0 {
			break
		}
	}
	if err := bw.WriteByte(0); err != nil {
		return sum, err
	}
	if err := writeUvarint(bw, uint64(sum.Keys)); err != nil {
		return sum, err
	}
	return sum, bw.Flush()
}

// dumpKeys writes one batch: DUMP and PEXPIRETIME of each key in one pipeline. A
// key gone between SCAN and DUMP is skipped.
func dumpKeys(ctx context.Context, c valkey.Client, w *bufio.Writer, keys []string, sum *Summary) error {
	if len(keys) == 0 {
		return nil
	}
	cmds := make(valkey.Commands, 0, 2*len(keys))
	for _, k := range keys {
		cmds = append(cmds, c.B().Dump().Key(k).Build(), c.B().Pexpiretime().Key(k).Build())
	}
	res := c.DoMulti(ctx, cmds...)
	for i, k := range keys {
		val, err := res[2*i].AsBytes()
		if valkey.IsValkeyNil(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("kvcopy: dump %q: %w", k, err)
		}
		at, err := res[2*i+1].AsInt64()
		if err != nil {
			return fmt.Errorf("kvcopy: pexpiretime %q: %w", k, err)
		}
		if at == -2 {
			continue // expired between the two
		}
		if err := w.WriteByte(1); err != nil {
			return err
		}
		for _, field := range [][]byte{[]byte(k), val} {
			if err := writeUvarint(w, uint64(len(field))); err != nil {
				return err
			}
			if _, err := w.Write(field); err != nil {
				return err
			}
		}
		if err := writeVarint(w, at); err != nil {
			return err
		}
		sum.Keys++
		sum.Bytes += int64(len(k) + len(val))
	}
	return nil
}

// ErrDamaged: the stream is not a Valkey copy, or it was cut short.
var ErrDamaged = errors.New("kvcopy: the stream is damaged or cut short")

// record is one key as the stream holds it.
type record struct {
	key, val []byte
	// at is when it expires (Unix milliseconds), or -1 for never.
	at int64
}

// walk reads a stream Dump wrote and calls fn for each key; it fails on a
// damaged or cut stream (the count at its end must match).
func walk(r io.Reader, fn func(record) error) (Summary, error) {
	br := bufio.NewReaderSize(r, 256<<10)
	m := make([]byte, len(magic))
	if _, err := io.ReadFull(br, m); err != nil || string(m) != magic {
		return Summary{}, ErrDamaged
	}
	var sum Summary
	for {
		tag, err := br.ReadByte()
		if err != nil {
			return sum, ErrDamaged
		}
		if tag == 0 {
			n, err := binary.ReadUvarint(br)
			if err != nil || int64(n) != sum.Keys {
				return sum, fmt.Errorf("%w: %d keys read, the copy says %d", ErrDamaged, sum.Keys, n)
			}
			return sum, nil
		}
		if tag != 1 {
			return sum, ErrDamaged
		}
		var rec record
		if rec.key, err = readField(br); err != nil {
			return sum, err
		}
		if rec.val, err = readField(br); err != nil {
			return sum, err
		}
		if rec.at, err = binary.ReadVarint(br); err != nil {
			return sum, ErrDamaged
		}
		sum.Keys++
		sum.Bytes += int64(len(rec.key) + len(rec.val))
		if err := fn(rec); err != nil {
			return sum, err
		}
	}
}

// Verify reads a stream through without restoring it: the weekly restore
// test's check of this part.
func Verify(r io.Reader) (Summary, error) {
	return walk(r, func(record) error { return nil })
}

// Load restores a stream Dump wrote into the client's database, replacing
// keys of the same name. Keys whose time ran out since the copy are not
// restored.
func Load(ctx context.Context, c valkey.Client, r io.Reader) (Summary, error) {
	var pending valkey.Commands
	flush := func() error {
		for _, res := range c.DoMulti(ctx, pending...) {
			if err := res.Error(); err != nil {
				return fmt.Errorf("kvcopy: restore: %w", err)
			}
		}
		pending = pending[:0]
		return nil
	}
	var expired int64
	sum, err := walk(r, func(rec record) error {
		if rec.at >= 0 && rec.at <= time.Now().UnixMilli() {
			expired++
			return nil
		}
		cmd := c.B().Restore().Key(string(rec.key))
		if rec.at < 0 {
			// RESTORE's 0: no expiry.
			pending = append(pending, cmd.Ttl(0).SerializedValue(valkey.BinaryString(rec.val)).Replace().Build())
		} else {
			pending = append(pending, cmd.Ttl(rec.at).SerializedValue(valkey.BinaryString(rec.val)).Replace().Absttl().Build())
		}
		if len(pending) >= batch {
			return flush()
		}
		return nil
	})
	sum.Expired = expired
	if err != nil {
		return sum, err
	}
	return sum, flush()
}

func readField(r *bufio.Reader) ([]byte, error) {
	n, err := binary.ReadUvarint(r)
	if err != nil || n > maxField {
		return nil, ErrDamaged
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, ErrDamaged
	}
	return b, nil
}

func writeUvarint(w *bufio.Writer, v uint64) error {
	var b [binary.MaxVarintLen64]byte
	_, err := w.Write(b[:binary.PutUvarint(b[:], v)])
	return err
}

func writeVarint(w *bufio.Writer, v int64) error {
	var b [binary.MaxVarintLen64]byte
	_, err := w.Write(b[:binary.PutVarint(b[:], v)])
	return err
}
