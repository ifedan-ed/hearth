package photoimport

import (
	"fmt"
	"io"

	"hearth/internal/importkit"
)

// SharedAlbum is an album shared at the source, and with whom: sharing in
// Hearth is set up by hand, so the report says what there was.
type SharedAlbum struct {
	Album string   `json:"album"`
	With  []string `json:"with"`
}

// Report is a run's whole account: importkit's, with what a photo
// library adds.
type Report struct {
	importkit.Report
	// Incremental: the source was asked only for what changed since the
	// last complete run.
	Incremental bool `json:"incremental"`
	// Counted is the source's own count of the account's photos and
	// videos (-1 unknown); Listed how many of those were listed. A gap is
	// what the account cannot read (the locked folder) or the trash.
	Counted int `json:"counted"`
	Listed  int `json:"listed"`
	// Notes are facts about the source and the run (the locked folder,
	// partner shares, albums kept without some photos).
	Notes []string `json:"notes,omitempty"`
	// Shared are the albums shared at the source.
	Shared []SharedAlbum `json:"shared,omitempty"`
}

// WriteText writes the report for a person to read.
func (r *Report) WriteText(w io.Writer) {
	how := ""
	if r.Incremental {
		how = ", only what changed since the last complete run"
	}
	fmt.Fprintf(w, "Immich %s into Hearth account %s (%s%s)\n", r.Source, r.User, r.Mode, how)
	if r.Counted >= 0 && !r.Incremental {
		fmt.Fprintf(w, "Immich counts %d photos and videos in the timeline and archive; %d listed.\n", r.Counted, r.Listed)
	}
	if len(r.Available) > 0 {
		fmt.Fprintln(w, "\nWhat can be copied:")
		for _, a := range r.Available {
			size := ""
			if a.Bytes > 0 {
				size = importkit.HumanBytes(a.Bytes)
			}
			fmt.Fprintf(w, "  %-8s %7d  %10s  %s\n", a.Kind, a.Items, size, a.Name)
		}
	}
	if len(r.Left) > 0 {
		fmt.Fprintln(w, "\nNever copied:")
		for _, s := range importkit.GroupItems(r.Left) {
			fmt.Fprintf(w, "  %s\n", s)
		}
	}
	for _, n := range r.Notes {
		fmt.Fprintf(w, "Note: %s\n", n)
	}
	if len(r.Shared) > 0 {
		fmt.Fprintln(w, "\nShared in Immich (share them in Hearth by hand if wanted):")
		for _, s := range r.Shared {
			fmt.Fprintf(w, "  %s: %v\n", s.Album, s.With)
		}
	}
	if len(r.Kinds) > 0 {
		fmt.Fprintln(w)
	}
	r.WriteKinds(w)
	r.WriteLimit(w, "photos and videos")
	r.WriteSpeed(w)
}
