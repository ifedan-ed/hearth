package mailsrc

import (
	"slices"
	"strconv"
	"testing"

	"hearth/internal/jmap"
)

// The batches take the oldest ids queued, never one twice, and forget
// what was destroyed or removed; the messages held stay within maxKept.
func TestBatches(t *testing.T) {
	b := newBatches()
	var ids []string
	for i := range 120 {
		ids = append(ids, "M"+strconv.Itoa(i))
	}
	b.queued(1, ids)
	b.queued(2, []string{"X"})
	b.drop(1, []string{"M2"})

	first := b.take(1, "M5")
	want := append([]string{"M5", "M0", "M1"}, ids[3:5]...)
	want = append(want, ids[6:51]...)
	if !slices.Equal(first, want) {
		t.Fatalf("first batch %v", first)
	}
	if second := b.take(1, "M51"); len(second) != readBatch || second[1] != "M52" || slices.Contains(second, "M5") {
		t.Fatalf("second batch %v", second)
	}

	b.keep(1, []jmap.Email{{ID: "M5", Subject: "Five"}})
	if e, ok := b.read(1, "M5"); !ok || e.Subject != "Five" {
		t.Fatal("a kept message is read back")
	}
	if _, ok := b.read(2, "M5"); ok {
		t.Fatal("kept per mailbox")
	}
	b.drop(1, []string{"M5"})
	if _, ok := b.read(1, "M5"); ok {
		t.Fatal("a destroyed message is not answered")
	}

	b.forget(1)
	if got := b.take(1, "M119"); len(got) != 1 {
		t.Fatalf("after forget: %v", got)
	}
	if got := b.take(2, "Y"); !slices.Equal(got, []string{"Y", "X"}) {
		t.Fatalf("other mailbox: %v", got)
	}

	var many []jmap.Email
	for i := range maxKept + 80 {
		many = append(many, jmap.Email{ID: "K" + strconv.Itoa(i)})
	}
	b.keep(3, many)
	if len(b.got) != maxKept {
		t.Fatalf("%d held", len(b.got))
	}
	if _, ok := b.read(3, "K0"); ok {
		t.Fatal("the oldest go first")
	}
}
