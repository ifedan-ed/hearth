//go:build !race

package archive

// raceOn: the race detector slows the large test, which then uses less.
const raceOn = false
