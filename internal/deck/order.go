package deck

// Ordering: stacks on a board and cards in a stack each carry a float
// position. A move places the item halfway between the neighbours it
// lands between, so it writes one row however long the stack. Halving
// runs out after some fifty moves into the same gap; then the stack is
// renumbered (1024, 2048, ...) in one statement and the move placed
// again. Every move holds the row lock of the stack (cards) or board
// (stacks) it changes, so concurrent moves are applied one after another
// against the order as it then is, never against a stale one.

// step is the gap between neighbours after a renumbering, and the
// distance a new first or last item is put from the current one.
const step = 1024

// minGap is the smallest gap still split; below it the stack is
// renumbered first.
const minGap = 1e-6

// slot is one item's place.
type slot struct {
	id  int64
	pos float64
}

// place finds the position for an item put right after the item with id
// after (0: first) among others (in order, without the item moved). ok is
// false when after is not among them (it moved or went meanwhile); full is
// true when the gap is too small to split, and the list must be
// renumbered first.
func place(others []slot, after int64) (pos float64, ok, full bool) {
	if after == 0 {
		if len(others) == 0 {
			return step, true, false
		}
		return others[0].pos - step, true, false
	}
	for i, o := range others {
		if o.id != after {
			continue
		}
		if i == len(others)-1 {
			return o.pos + step, true, false
		}
		next := others[i+1].pos
		if next-o.pos < minGap {
			return 0, true, true
		}
		return o.pos + (next-o.pos)/2, true, false
	}
	return 0, false, false
}

// last is the position after every item in others.
func last(others []slot) float64 {
	if len(others) == 0 {
		return step
	}
	return others[len(others)-1].pos + step
}

// without is the list without one item.
func without(list []slot, id int64) []slot {
	out := make([]slot, 0, len(list))
	for _, s := range list {
		if s.id != id {
			out = append(out, s)
		}
	}
	return out
}
