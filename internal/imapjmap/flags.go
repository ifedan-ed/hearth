package imapjmap

import (
	"strings"

	"github.com/emersion/go-imap/v2"
)

// IMAP system flags and the JMAP keywords they are (RFC 8621 4.1.1).
var systemFlags = map[imap.Flag]string{
	imap.FlagSeen:     "$seen",
	imap.FlagFlagged:  "$flagged",
	imap.FlagAnswered: "$answered",
	imap.FlagDraft:    "$draft",
}

// Keywords that IMAP spells differently from JMAP's lower case.
var keywordFlags = map[string]imap.Flag{
	"$seen":      imap.FlagSeen,
	"$flagged":   imap.FlagFlagged,
	"$answered":  imap.FlagAnswered,
	"$draft":     imap.FlagDraft,
	"$forwarded": "$Forwarded",
	"$junk":      "$Junk",
	"$notjunk":   "$NotJunk",
	"$phishing":  "$Phishing",
}

// keywordsOf maps flags to keywords; deleted reports \Deleted, which is
// not a keyword: such a message is waiting to be expunged and is hidden.
func keywordsOf(flags []imap.Flag) (kw map[string]bool, deleted bool) {
	kw = map[string]bool{}
	for _, f := range flags {
		switch {
		case f == imap.FlagDeleted:
			deleted = true
		case f == imap.Flag(`\Recent`):
		case systemFlags[f] != "":
			kw[systemFlags[f]] = true
		case strings.HasPrefix(string(f), `\`):
			// Other system flags have no keyword.
		default:
			kw[strings.ToLower(string(f))] = true
		}
	}
	return kw, deleted
}

// flagOf is the IMAP flag for a keyword; ok is false for a keyword IMAP
// cannot store (it must be an atom: no spaces, brackets, quotes).
func flagOf(keyword string) (imap.Flag, bool) {
	k := strings.ToLower(keyword)
	if f, ok := keywordFlags[k]; ok {
		return f, true
	}
	if k == "" || strings.ContainsAny(k, " ()[]{}%*\"\\]\x7f") {
		return "", false
	}
	for _, r := range k {
		if r < 0x21 || r > 0x7e {
			return "", false
		}
	}
	return imap.Flag(keyword), true
}
