//go:build race

package officerepair

// raceOn: the race detector makes the repair over ten times slower
// (2.1 s of processor time without it, 28.8 s with it, 2026-11-26), so the
// speed budget is held without it (CI runs the budget tests again without
// -race).
const raceOn = true
