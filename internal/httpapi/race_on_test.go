//go:build race

package httpapi_test

// raceOn: the race detector makes every request several times slower
// (the photo timeline's spine: about 100 ms with it, under 40 ms
// without), so the time budgets are held only without it; the sizes are
// held either way. CI runs the budget tests again without -race
// (.forgejo/workflows/ci.yml, "Speed budgets without the race detector").
const raceOn = true
