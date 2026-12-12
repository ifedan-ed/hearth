package mailapp

import (
	"slices"
	"testing"

	"hearth/internal/jmap"
)

// TestLinkPlan: a link above the lower of the threshold and the server's
// stated limits, in the files' order, as the web composer's chooseMode;
// a server that states nothing leaves the threshold alone.
func TestLinkPlan(t *testing.T) {
	const mb = 1 << 20
	cases := []struct {
		name      string
		carried   int64
		sizes     []int64
		threshold int64
		limits    jmap.AttachLimits
		want      []bool
	}{
		{"over the threshold", 0, []int64{12 * mb, 2 * mb}, 10 * mb, jmap.AttachLimits{PerMessage: 50 * mb}, []bool{true, false}},
		// Hearth Mail set to 5 MB under a 10 MB threshold: the server's
		// limit is the lower, so a 6 MB file goes as a link.
		{"server limit lower", 0, []int64{6 * mb, 4 * mb}, 10 * mb, jmap.AttachLimits{PerMessage: 5 * mb}, []bool{true, false}},
		{"together over the server's limit", 0, []int64{4 * mb, 5 * mb, 1 * mb}, 10 * mb, jmap.AttachLimits{PerMessage: 8 * mb}, []bool{false, true, false}},
		{"single blob over maxSizeUpload", 0, []int64{3 * mb}, 10 * mb, jmap.AttachLimits{Upload: 2 * mb}, []bool{true}},
		{"SIZE on the wire", 0, []int64{7 * mb}, 10 * mb, jmap.AttachLimits{Wire: 10 * mb}, []bool{false}},
		{"SIZE on the wire, base64 too big", 0, []int64{9 * mb}, 20 * mb, jmap.AttachLimits{Wire: 10 * mb}, []bool{true}},
		{"no stated limits: the threshold alone", 0, []int64{9 * mb, 9 * mb, 11 * mb}, 10 * mb, jmap.AttachLimits{}, []bool{false, false, true}},
		// A forward already carrying 7 MB under an 8 MB server limit: a
		// 2 MB file added goes as a link, a 1 MB one still fits.
		{"after what a forward carries", 7 * mb, []int64{2 * mb, 1 * mb}, 10 * mb, jmap.AttachLimits{PerMessage: 8 * mb}, []bool{true, false}},
	}
	for _, c := range cases {
		if got := LinkPlan(c.carried, c.sizes, c.threshold, c.limits); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestLinksText(t *testing.T) {
	got := LinksText([]FileLink{{URL: "https://h/s/abc", Name: "a.pdf", Size: 12 << 20}, {URL: "https://h/s/def", Name: "b.zip", Size: 1536}})
	if got != "\n\na.pdf (12 MB): https://h/s/abc\nb.zip (1.5 KB): https://h/s/def" {
		t.Fatalf("%q", got)
	}
	if LinksText(nil) != "" {
		t.Fatal("no links, no block")
	}
}
