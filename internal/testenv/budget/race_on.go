//go:build race

package budget

// RaceOn: the race detector slows and grows every piece of work several
// times over, so time and allocation budgets are measured without it (CI
// runs the budget tests again without -race for them).
const RaceOn = true
