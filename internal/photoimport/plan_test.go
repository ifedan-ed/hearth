package photoimport

import (
	"context"
	"strings"
	"testing"
	"time"

	"hearth/internal/files"
	"hearth/internal/importkit"
)

// Units: a Live Photo's video with its still (the still first, whichever
// is listed first), a RAW with the one JPEG of its name and second, a
// lone video whose still is not listed on its own, and the order by
// placing time.
func TestUnits(t *testing.T) {
	t0 := time.Date(2025, 8, 14, 9, 0, 0, 0, time.UTC)
	as := []Asset{
		{ID: "v", Name: "LIVE.MOV", Video: true, Placed: t0},
		{ID: "s", Name: "LIVE.HEIC", LiveVideo: "v", Placed: t0.Add(time.Second)},
		{ID: "j", Name: "DSC_1.JPG", Placed: t0.Add(time.Hour)},
		{ID: "r", Name: "dsc_1.nef", Placed: t0.Add(time.Hour)},
		{ID: "j2", Name: "DSC_2.JPG", Placed: t0.Add(2 * time.Hour)},
		{ID: "r2", Name: "DSC_2.NEF", Placed: t0.Add(2 * time.Hour)},
		{ID: "r3", Name: "DSC_2.DNG", Placed: t0.Add(2 * time.Hour)}, // two RAWs: neither paired
		{ID: "o", Name: "ORPHAN.MOV", Video: true, Placed: t0.Add(-time.Hour)},
		{ID: "x", Name: "LATE.JPG", Placed: t0.Add(3 * time.Hour)},
	}
	as[7].Video = true
	got := []string{}
	for _, u := range units(as, files.TypeOf) {
		var ids []string
		for _, m := range u.members {
			ids = append(ids, m.a.ID)
		}
		got = append(got, strings.Join(ids, "+"))
	}
	if strings.Join(got, " ") != "o s+v j+r j2 r2 r3 x" {
		t.Errorf("units %v", got)
	}
}

// The ledger's tag changes with the content only.
func TestSourceTag(t *testing.T) {
	a := Asset{SHA1: []byte{1, 2, 3}, Size: 10, Description: "x"}
	b := a
	b.Description, b.Favourite = "y", true
	if sourceTag(a) != sourceTag(b) {
		t.Error("details changed the content tag")
	}
	b.SHA1 = []byte{9}
	if sourceTag(a) == sourceTag(b) {
		t.Error("new content, same tag")
	}
}

// The marks: set by a first copy (a favourite only added, never taken
// from a file the person starred); then followed when the source changes
// and Hearth still has what the import set; kept, and said, when the
// person changed it in Hearth.
func TestMark(t *testing.T) {
	r := &run{}
	m := &member{a: Asset{Name: "a.jpg"}}
	yes, no := true, false
	for _, c := range []struct {
		name          string
		applied       *bool
		now, src, add bool
		want          *bool
		set, reported bool
	}{
		{"first, source says yes", nil, false, true, true, &yes, true, false},
		{"first, the person's own star stays", nil, true, false, true, &no, false, false},
		{"first, archive follows the source", nil, true, false, false, &no, true, false},
		{"unchanged", &yes, true, true, true, &yes, false, false},
		{"the source changed, Hearth did not", &yes, true, false, true, &no, true, false},
		{"Hearth changed, the source did not", &yes, false, true, true, &yes, false, true},
		{"both changed alike", &yes, false, false, true, &no, false, false},
	} {
		dk := importkit.NewKind("details")
		set := false
		got, err := r.mark(context.Background(), m, "favourite", c.applied, c.now, c.src, c.add, dk, func(bool) error { set = true; return nil })
		if err != nil || !eqBool(got, c.want) || set != c.set || (len(dk.Skipped) > 0) != c.reported {
			t.Errorf("%s: applied %v set %v reported %v", c.name, *got, set, dk.Skipped)
		}
	}
}
