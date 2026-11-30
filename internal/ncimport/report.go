package ncimport

import (
	"fmt"
	"io"

	"hearth/internal/importkit"
)

// Folder is a top-level folder and what it holds, so a person can choose
// what to give --files.
type Folder struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	// Left says why it would not be copied (shared with the account...).
	Left string `json:"left,omitempty"`
}

// Report is a run's whole account: importkit's, with Nextcloud's
// top-level folders.
type Report struct {
	importkit.Report
	// Folders at the top of the account (listing and dry runs).
	Folders []Folder `json:"folders,omitempty"`
}

// WriteText writes the report for a person to read.
func (r *Report) WriteText(w io.Writer) {
	fmt.Fprintf(w, "Nextcloud %s into Hearth account %s (%s)\n", r.Source, r.User, r.Mode)
	if len(r.Available) > 0 {
		fmt.Fprintln(w, "\nWhat can be copied:")
		for _, a := range r.Available {
			fmt.Fprintf(w, "  %-13s %-40s %d items\n", a.Kind, a.Name, a.Items)
		}
	}
	if len(r.Folders) > 0 {
		fmt.Fprintln(w, "\nTop-level folders (for --files):")
		for _, f := range r.Folders {
			left := ""
			if f.Left != "" {
				left = "  (not copied: " + f.Left + ")"
			}
			fmt.Fprintf(w, "  %-40s %10s%s\n", f.Path, importkit.HumanBytes(f.Bytes), left)
		}
	}
	r.WriteLeft(w)
	if len(r.Kinds) > 0 {
		fmt.Fprintln(w)
	}
	r.WriteKinds(w)
	r.WriteLimit(w, "files")
	r.WriteSpeed(w)
}
