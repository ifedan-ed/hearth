package quota

import (
	"testing"
	"time"
)

func ptr(v int64) *int64 { return &v }

// TestResolve holds the rule: own, then the largest group's, then the
// default, then no limit.
func TestResolve(t *testing.T) {
	small, big := GroupQuota{Name: "Small", Limit: 10}, GroupQuota{Name: "Big", Limit: 50}
	cases := []struct {
		name string
		in   Inputs
		want EffectiveQuota
	}{
		{"nothing set: no limit", Inputs{}, EffectiveQuota{Limit: -1, Source: SourceNone}},
		{"default only", Inputs{Default: ptr(20)}, EffectiveQuota{Limit: 20, Source: SourceDefault}},
		{"a default of 0 is a limit", Inputs{Default: ptr(0)}, EffectiveQuota{Limit: 0, Source: SourceDefault}},
		{"a group beats the default, even a smaller one", Inputs{Groups: []GroupQuota{small}, Default: ptr(20)},
			EffectiveQuota{Limit: 10, Source: SourceGroup, Group: "Small"}},
		{"the largest group wins", Inputs{Groups: []GroupQuota{small, big}, Default: ptr(20)},
			EffectiveQuota{Limit: 50, Source: SourceGroup, Group: "Big"}},
		{"the largest group wins in any order", Inputs{Groups: []GroupQuota{big, small}},
			EffectiveQuota{Limit: 50, Source: SourceGroup, Group: "Big"}},
		{"equal groups: the first by name", Inputs{Groups: []GroupQuota{{Name: "beta", Limit: 5}, {Name: "Alpha", Limit: 5}}},
			EffectiveQuota{Limit: 5, Source: SourceGroup, Group: "Alpha"}},
		{"own beats groups and the default", Inputs{Own: ptr(3), Groups: []GroupQuota{big}, Default: ptr(20)},
			EffectiveQuota{Limit: 3, Source: SourceOwn}},
		{"own 0 is a limit", Inputs{Own: ptr(0), Groups: []GroupQuota{big}}, EffectiveQuota{Limit: 0, Source: SourceOwn}},
		{"own No limit beats groups and the default", Inputs{Own: ptr(-1), Groups: []GroupQuota{small}, Default: ptr(20)},
			EffectiveQuota{Limit: -1, Source: SourceOwn}},
	}
	for _, c := range cases {
		if got := Resolve(c.in); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// TestInherited is what applies without the person's own quota.
func TestInherited(t *testing.T) {
	in := Inputs{Own: ptr(3), Groups: []GroupQuota{{Name: "Staff", Limit: 50}}, Default: ptr(20)}
	if got := Inherited(in); got != (EffectiveQuota{Limit: 50, Source: SourceGroup, Group: "Staff"}) {
		t.Fatalf("inherited %+v", got)
	}
	if in.Own == nil || *in.Own != 3 {
		t.Fatal("Inherited changed its argument")
	}
	if got := Inherited(Inputs{Own: ptr(-1)}); got != (EffectiveQuota{Limit: -1, Source: SourceNone}) {
		t.Fatalf("inherited nothing %+v", got)
	}
}

// TestOwnValues: the API's own quota and the stored one map both ways.
func TestOwnValues(t *testing.T) {
	for _, api := range []int64{OwnNone, OwnNoLimit, 0, 1, 5 << 30} {
		stored, ok := DBOwn(api)
		if !ok || APIOwn(stored) != api {
			t.Errorf("%d: stored %v ok %v, back %d", api, stored, ok, APIOwn(stored))
		}
	}
	if s, _ := DBOwn(OwnNone); s != nil {
		t.Error("none is stored as NULL")
	}
	if s, _ := DBOwn(OwnNoLimit); s == nil || *s != -1 {
		t.Error("no limit is stored as -1")
	}
	if _, ok := DBOwn(-3); ok {
		t.Error("-3 is taken")
	}
}

// Meetings are counted in minutes, and -1 is no limit there too.
func TestLongestMeeting(t *testing.T) {
	for _, c := range []struct {
		in   Inputs
		want time.Duration
		text string
	}{
		{Inputs{}, 0, "0 minutes"},
		{Inputs{Own: ptr(-1), Default: ptr(30)}, 0, "0 minutes"},
		{Inputs{Default: ptr(1)}, time.Minute, "1 minute"},
		{Inputs{Groups: []GroupQuota{{Name: "Staff", Limit: 60}}, Default: ptr(120)}, time.Hour, "1 hour"},
		{Inputs{Own: ptr(150)}, 150 * time.Minute, "2 hours 30 minutes"},
	} {
		if got := Longest(c.in); got != c.want || lengthText(got) != c.text {
			t.Errorf("%+v: %v %q, want %v %q", c.in, got, lengthText(got), c.want, c.text)
		}
	}
}
