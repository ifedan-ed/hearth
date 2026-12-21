// Package etag reads a version tag that a client sends back (If-Match,
// expectedEtag) as the bare value Hearth stores.
//
// Hearth's tags are strong. A proxy that compresses a response on the way
// (the live site's gzip) marks the same tag weak, W/"abc": the bytes it
// names are Hearth's, only encoded for the trip, so a client that echoes
// the tag it was given still means that version. Comparing the header as
// it came refused every save of a compressed text file with 412.
package etag

import "strings"

// Bare is the tag without its weak marker and quotes: `W/"abc"`, `"abc"`
// and `abc` all give "abc"; "*" stays "*".
func Bare(tag string) string {
	return strings.Trim(strings.TrimPrefix(strings.TrimSpace(tag), "W/"), `"`)
}
