//go:build race

package index

// raceOn: the race detector slows the search several times over, so its
// speed budget is held without it (CI runs TestSearchBudget again without
// -race).
const raceOn = true
