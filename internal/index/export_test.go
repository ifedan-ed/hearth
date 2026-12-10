package index

// RaceOn is raceOn for the package's outside tests (stream_test.go),
// whose memory budget the race detector would distort.
const RaceOn = raceOn

// SetBookChars sets the bound on a paged document's text for a test
// (bookChars) and gives the way back.
func SetBookChars(n int) (restore func()) {
	was := bookChars
	bookChars = n
	return func() { bookChars = was }
}
