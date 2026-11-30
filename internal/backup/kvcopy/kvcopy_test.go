package kvcopy_test

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"hearth/internal/backup/kvcopy"
	"hearth/internal/testenv"
)

// TestDumpAndLoad: every type comes back, expiry moments are kept, keys
// that expired since the copy stay out, and a cut stream is refused.
func TestDumpAndLoad(t *testing.T) {
	ctx := context.Background()
	c := testenv.Valkey(t)
	for i := range 1200 {
		if err := c.Do(ctx, c.B().Set().Key(fmt.Sprintf("s:%d", i)).Value(fmt.Sprintf("v%d\x00binary", i)).Build()).Error(); err != nil {
			t.Fatal(err)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(c.Do(ctx, c.B().Hset().Key("h").FieldValue().FieldValue("a", "1").FieldValue("b", "2").Build()).Error())
	must(c.Do(ctx, c.B().Zadd().Key("z").ScoreMember().ScoreMember(1, "one").ScoreMember(2, "two").Build()).Error())
	must(c.Do(ctx, c.B().Set().Key("session").Value("s").Ex(time.Hour).Build()).Error())
	must(c.Do(ctx, c.B().Set().Key("soon").Value("s").Px(300*time.Millisecond).Build()).Error())
	wantExpire, _ := c.Do(ctx, c.B().Pexpiretime().Key("session").Build()).AsInt64()

	var buf bytes.Buffer
	sum, err := kvcopy.Dump(ctx, c, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Keys != 1204 {
		t.Fatalf("dumped %d keys", sum.Keys)
	}
	time.Sleep(400 * time.Millisecond)
	must(c.Do(ctx, c.B().Flushdb().Build()).Error())
	got, err := kvcopy.Load(ctx, c, bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if got.Expired != 1 {
		t.Fatalf("expired %d, want 1 (soon)", got.Expired)
	}
	n, _ := c.Do(ctx, c.B().Dbsize().Build()).AsInt64()
	if n != 1203 {
		t.Fatalf("%d keys after the load", n)
	}
	if v, _ := c.Do(ctx, c.B().Get().Key("s:7").Build()).ToString(); v != "v7\x00binary" {
		t.Fatalf("s:7 = %q", v)
	}
	if v, _ := c.Do(ctx, c.B().Hget().Key("h").Field("b").Build()).ToString(); v != "2" {
		t.Fatalf("h.b = %q", v)
	}
	if v, _ := c.Do(ctx, c.B().Zscore().Key("z").Member("two").Build()).AsFloat64(); v != 2 {
		t.Fatalf("z.two = %v", v)
	}
	if at, _ := c.Do(ctx, c.B().Pexpiretime().Key("session").Build()).AsInt64(); at != wantExpire {
		t.Fatalf("session expires at %d, was %d", at, wantExpire)
	}
	if _, err := kvcopy.Load(ctx, c, bytes.NewReader(buf.Bytes()[:buf.Len()-3])); err == nil {
		t.Fatal("a cut stream loaded")
	}
}
