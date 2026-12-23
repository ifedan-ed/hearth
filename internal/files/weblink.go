package files

import (
	"net/url"
	"strings"
)

// WebLink is where a file or folder of a person's own tree opens in the web
// app: each part of its path escaped, so that a "#" or "?" in a name stays
// part of the address.
func WebLink(p string) string {
	link := "/files/all"
	for part := range strings.SplitSeq(p, "/") {
		if part != "" {
			link += "/" + url.PathEscape(part)
		}
	}
	return link
}
