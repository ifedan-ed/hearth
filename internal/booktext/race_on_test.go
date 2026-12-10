//go:build race

package booktext

// raceOn: the race detector slows everything several times over; speed
// budgets are checked without it (RUNNER_NO_RACE=1 benchrun go-test).
const raceOn = true
