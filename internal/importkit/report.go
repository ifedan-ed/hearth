package importkit

import (
	"fmt"
	"io"
	"sort"
	"sync"
	"time"
)

// Item is one thing named in a report: skipped or failed, and why.
type Item struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// KindReport is what happened to one kind (calendars, events, files,
// photos...). In a dry run the counts are what would happen.
type KindReport struct {
	Kind      string `json:"kind"`
	Created   int    `json:"created"`
	Updated   int    `json:"updated"`
	Unchanged int    `json:"unchanged"`
	// Present: not copied because the account already holds the same
	// bytes (found by hash), with their size; what the source says of them
	// is applied to the file that is there.
	Present      int   `json:"present,omitempty"`
	PresentBytes int64 `json:"presentBytes,omitempty"`
	// Bytes copied (in a dry run: to copy). Nextcloud's files count their
	// earlier versions too, except in a dry run, which does not list
	// versions.
	Bytes   int64   `json:"bytes"`
	Skipped []Item  `json:"skipped"`
	Failed  []Item  `json:"failed"`
	Seconds float64 `json:"seconds"`

	mu    sync.Mutex
	start time.Time
}

// NewKind starts a kind's count (its clock runs from now).
func NewKind(kind string) *KindReport {
	return &KindReport{Kind: kind, Skipped: []Item{}, Failed: []Item{}, start: time.Now()}
}

// Count adds one item done with action a and n bytes.
func (k *KindReport) Count(a Action, n int64) {
	k.mu.Lock()
	defer k.mu.Unlock()
	switch a {
	case Create:
		k.Created++
	case Update:
		k.Updated++
	case Unchanged:
		k.Unchanged++
	}
	if a == Create || a == Update {
		k.Bytes += n
	}
}

// CountPresent adds one item found already in the account, of n bytes.
func (k *KindReport) CountPresent(n int64) {
	k.mu.Lock()
	k.Present++
	k.PresentBytes += n
	k.mu.Unlock()
}

// Skip names an item left, and why.
func (k *KindReport) Skip(kind, name, reason string) {
	k.mu.Lock()
	k.Skipped = append(k.Skipped, Item{Kind: kind, Name: name, Reason: reason})
	k.mu.Unlock()
}

// Fail names an item that could not be copied, and why.
func (k *KindReport) Fail(kind, name string, err error) {
	k.mu.Lock()
	k.Failed = append(k.Failed, Item{Kind: kind, Name: name, Reason: err.Error()})
	k.mu.Unlock()
}

// Done stops the kind's clock.
func (k *KindReport) Done() { k.Seconds = time.Since(k.start).Seconds() }

// Listed is one line of a listing: something that could be copied and how
// many items it holds (a calendar, the notes, the photos), with their
// bytes where known.
type Listed struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Items int    `json:"items"`
	Bytes int64  `json:"bytes,omitempty"`
}

// Report is the part of a run's account every importer has. Importers
// embed it and add their own (Nextcloud's folders, Immich's counts).
type Report struct {
	Source string    `json:"source"`
	User   string    `json:"user"`
	Mode   string    `json:"mode"` // "list", "dry-run", "copy"
	Start  time.Time `json:"start"`
	// Kinds in the order they ran.
	Kinds []*KindReport `json:"kinds"`
	// Available is what could be copied (listing).
	Available []Listed `json:"available,omitempty"`
	// Left is what is never copied, and why.
	Left []Item `json:"left,omitempty"`
	// LimitReached: --max-bytes stopped the copy; LeftFiles and LeftBytes
	// are what was not copied because of it.
	LimitReached bool    `json:"limitReached"`
	LeftFiles    int     `json:"leftFiles"`
	LeftBytes    int64   `json:"leftBytes"`
	Seconds      float64 `json:"seconds"`
	// ItemsPerSecond and MBPerSecond are the copy's speed (every kind
	// together; MB is 10^6 bytes).
	ItemsPerSecond float64 `json:"itemsPerSecond"`
	MBPerSecond    float64 `json:"mbPerSecond"`
}

// Kind starts the count of a kind, in the report's order.
func (r *Report) Kind(name string) *KindReport {
	k := NewKind(name)
	r.Kinds = append(r.Kinds, k)
	return k
}

// Finish works out the totals.
func (r *Report) Finish() {
	r.Seconds = time.Since(r.Start).Seconds()
	var items int
	var bytes int64
	for _, k := range r.Kinds {
		items += k.Created + k.Updated
		bytes += k.Bytes
	}
	if r.Seconds > 0 && r.Mode == "copy" {
		r.ItemsPerSecond = float64(items) / r.Seconds
		r.MBPerSecond = float64(bytes) / 1e6 / r.Seconds
	}
}

// Failures counts what failed, for the command's exit status.
func (r *Report) Failures() int {
	n := 0
	for _, k := range r.Kinds {
		n += len(k.Failed)
	}
	return n
}

// Verb is how the report's mode reads in a line ("copied", "would copy").
func (r *Report) Verb() string {
	return map[string]string{"copy": "copied", "dry-run": "would copy", "list": "can copy"}[r.Mode]
}

// WriteKinds writes one line per kind with its skipped and failed items.
func (r *Report) WriteKinds(w io.Writer) {
	verb := r.Verb()
	for _, k := range r.Kinds {
		present := ""
		if k.Present > 0 {
			present = fmt.Sprintf(", %d already present (%s)", k.Present, HumanBytes(k.PresentBytes))
		}
		fmt.Fprintf(w, "%-13s %s %d new, %d updated, %d unchanged%s, %d skipped, %d failed, %s (%.1f s)\n", k.Kind+":", verb,
			k.Created, k.Updated, k.Unchanged, present, len(k.Skipped), len(k.Failed), HumanBytes(k.Bytes), k.Seconds)
		for _, s := range GroupItems(k.Skipped) {
			fmt.Fprintf(w, "    skipped %s\n", s)
		}
		for _, f := range k.Failed {
			fmt.Fprintf(w, "    FAILED %s %s: %s\n", f.Kind, f.Name, f.Reason)
		}
	}
}

// WriteLeft writes what is never copied.
func (r *Report) WriteLeft(w io.Writer) {
	if len(r.Left) == 0 {
		return
	}
	fmt.Fprintln(w, "\nNever copied:")
	for _, l := range r.Left {
		fmt.Fprintf(w, "  %s %s: %s\n", l.Kind, l.Name, l.Reason)
	}
}

// WriteLimit and WriteSpeed write the closing lines.
func (r *Report) WriteLimit(w io.Writer, what string) {
	if r.LimitReached {
		fmt.Fprintf(w, "\n--max-bytes reached: %d %s (%s) not copied; run again with a higher limit.\n", r.LeftFiles, what, HumanBytes(r.LeftBytes))
	}
}

func (r *Report) WriteSpeed(w io.Writer) {
	if r.Mode == "copy" {
		fmt.Fprintf(w, "\nDone in %.1f s: %.1f items/s, %.1f MB/s.\n", r.Seconds, r.ItemsPerSecond, r.MBPerSecond)
	}
}

// GroupItems lists skipped items, the many skipped for one reason folded
// into one line after the first few.
func GroupItems(items []Item) []string {
	byReason := map[string][]Item{}
	var reasons []string
	for _, it := range items {
		if _, ok := byReason[it.Reason]; !ok {
			reasons = append(reasons, it.Reason)
		}
		byReason[it.Reason] = append(byReason[it.Reason], it)
	}
	sort.Strings(reasons)
	var out []string
	for _, reason := range reasons {
		its := byReason[reason]
		for i, it := range its {
			if i == 5 {
				out = append(out, fmt.Sprintf("... and %d more: %s", len(its)-5, reason))
				break
			}
			out = append(out, fmt.Sprintf("%s %s: %s", it.Kind, it.Name, reason))
		}
	}
	return out
}

// HumanBytes writes n in KiB, MiB, GiB.
func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
