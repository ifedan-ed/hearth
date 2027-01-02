//go:build race

package preview

// raceOn: the race detector maps far more memory than it uses, so the PDF
// process of a test run with it starts without its memory bound.
const raceOn = true
