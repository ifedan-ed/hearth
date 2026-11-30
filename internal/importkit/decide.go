package importkit

// What to do with one item, decided from three things only: what the
// source says of it now, what the ledger says an earlier run copied, and
// what Hearth has at the destination. Every importer and every kind goes
// through Decide, so the rules hold the same everywhere; they are in
// docs/decisions.md ("the Nextcloud importer", "the Immich importer").

// Action is what happens to one item.
type Action int

const (
	// Create: copy it; nothing is there.
	Create Action = iota
	// Update: copy it again over the earlier copy, which Hearth has not
	// changed since.
	Update
	// Unchanged: the earlier copy is current; nothing is read or written.
	Unchanged
	// Skip: leave it, for the reason given.
	Skip
)

func (a Action) String() string {
	return [...]string{"create", "update", "unchanged", "skip"}[a]
}

// Dest is what Hearth has where an item would go.
type Dest struct {
	Exists bool
	// Tag is its etag (files, objects, pages) or a fingerprint of the
	// settings the importer writes (collections).
	Tag string
}

// Decision is Decide's answer.
type Decision struct {
	Action Action
	// Reason says why an item is skipped.
	Reason string
	// Overwrite: the destination is the importer's own unfinished copy,
	// to be written over without a condition.
	Overwrite bool
}

// Reasons an item is skipped.
const (
	ReasonExists        = "already in Hearth, not made by an import"
	ReasonChangedHere   = "changed in Hearth since it was copied; kept"
	ReasonRemovedHere   = "removed in Hearth since it was copied; not copied again"
	ReasonInsideSkipped = "in a folder that was skipped"
)

// Decide applies the rules:
//
//   - Never copied: copied, unless something is already at the
//     destination, which is left alone (never renamed, never merged).
//   - Begun and not finished (an interrupted run): copied again over the
//     unfinished copy.
//   - Copied before and gone from Hearth since: the person removed it;
//     not brought back.
//   - Copied before and changed in Hearth since: kept as it is, whatever
//     the source did.
//   - Copied before, the same at the source: nothing to do.
//   - Copied before, changed at the source only: copied again.
func Decide(srcTag string, rec *Record, d Dest) Decision {
	switch {
	case rec == nil && d.Exists:
		return Decision{Action: Skip, Reason: ReasonExists}
	case rec == nil:
		return Decision{Action: Create}
	case rec.Pending():
		return Decision{Action: Create, Overwrite: d.Exists}
	case !d.Exists:
		return Decision{Action: Skip, Reason: ReasonRemovedHere}
	case d.Tag != rec.TargetTag:
		return Decision{Action: Skip, Reason: ReasonChangedHere}
	case srcTag == rec.SourceTag:
		return Decision{Action: Unchanged}
	}
	return Decision{Action: Update}
}
