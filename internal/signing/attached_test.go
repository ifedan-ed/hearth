package signing

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func attachedStream(data []byte, flate bool) []byte {
	dict := "/Type /EmbeddedFile"
	if flate {
		var b bytes.Buffer
		w := zlib.NewWriter(&b)
		_, _ = w.Write(data)
		_ = w.Close()
		data, dict = b.Bytes(), dict+"/Filter /FlateDecode"
	}
	return fmt.Appendf(nil, "1 0 obj\n<<%s/Length %d>>\nstream\r\n%s\nendstream\nendobj\n", dict, len(data), data)
}

// The trail is found after other attachments, large ones too.
func TestAttachedJSON(t *testing.T) {
	other := attachedStream([]byte(`{"format":"something else"}`), true)
	large := attachedStream(make([]byte, 200<<20), true)
	want := `{"format":"x-trail/1","n":1}`
	for _, flate := range []bool{false, true} {
		doc := slicesJoin(other, large, attachedStream([]byte(want), flate))
		if got, err := attachedJSON(context.Background(), doc, "x-trail/1"); err != nil || string(got) != want {
			t.Errorf("flate %v: %q, %v", flate, got, err)
		}
	}
	if got, err := attachedJSON(context.Background(), other, "x-trail/1"); got != nil || err != nil {
		t.Errorf("no such attachment: %q, %v", got, err)
	}
}

func slicesJoin(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

// crafted names a great many attachments over one stream that unpacks to
// 64 MB: a small file.
func crafted() []byte {
	return slicesJoin([]byte(strings.Repeat("/Type /EmbeddedFile/FlateDecode ", 200_000)), attachedStream(make([]byte, 64<<20), true))
}

func TestAttachedJSONEnds(t *testing.T) {
	small := attachedStream([]byte("{}"), true)
	trails := attachedStream([]byte(`{"format":"x-trail/1",`+strings.Repeat(" ", 30<<20)), true)
	for _, c := range []struct {
		name string
		doc  []byte
		want error
	}{
		{"one stream many times", crafted(), nil},
		{"more attachments than are looked through", bytes.Repeat(small, maxLooked+1), errTrailUnread},
		{"broken trails that unpack to much", bytes.Repeat(trails, 20), errTrailUnread},
	} {
		start := time.Now()
		got, err := attachedJSON(context.Background(), c.doc, "x-trail/1")
		if got != nil || !errors.Is(err, c.want) {
			t.Errorf("%s: %d bytes, %v; want %v", c.name, len(got), err, c.want)
		}
		if took := time.Since(start); took > 30*time.Second {
			t.Errorf("%s: %v", c.name, took)
		} else {
			t.Logf("%s: %d KB in %v", c.name, len(c.doc)>>10, took)
		}
	}
}

// Nobody waits for it any more: it stops.
func TestAttachedJSONStopsWhenLeft(t *testing.T) {
	ctx, leave := context.WithCancel(context.Background())
	leave()
	if _, err := attachedJSON(ctx, attachedStream([]byte("{}"), true), "x-trail/1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}
