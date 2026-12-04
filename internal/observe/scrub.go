package observe

import (
	"context"
	"hash/maphash"
	"log/slog"
	"strconv"
)

// What a log line may not carry in clear (docs/decisions.md, 2026-11-28,
// "Logs without personal content"): a file's or folder's name or path, a
// person's name, address or login, a mail's subject, a search, a message's
// text, a token or a secret. The code logs ids (file, user, account, job,
// run) wherever it can; this is the net under it, applied to every line by
// the handler (scrubHandler) and to error reports (capture), by key:
//
//   - pseudonymous keys (classOf) become "~" and 8 hex digits, a keyed hash of the value
//     (hash/maphash, a seed made at start): the same file names the same
//     pseudonym in one process's lines, so repeats can be counted, but the
//     name cannot be guessed back by hashing candidates.
//   - secret keys become "[redacted]".
//   - "err", "reason", "body" and "message" (texts from elsewhere: an
//     error, an engine's or a remote server's answer) keep their words but
//     lose what looks like an address, a token or a query (redact), and are
//     cut at 500 bytes.
//
// A numeric value under a pseudonym key ("user": 7) is an id and stays.
// keyClass is what the policy does with a key: one switch, which the
// compiler turns into a few comparisons on the length and the bytes (a
// map lookup hashes the key first; this runs for every attribute of
// every line).
type keyClass uint8

const (
	keep keyClass = iota
	pseudonymous
	secret
	text
)

func classOf(key string) keyClass {
	switch key {
	case "path", "dir", "name", "filename", "title", "subject", "to", "from", "email",
		"username", "login", "q", "query", "user", "text":
		return pseudonymous
	case "token", "secret", "password", "authorization", "cookie",
		// A bot's address may carry a secret of its own, and a delivery's
		// signature is made with one (internal/talkbots).
		"url", "signature":
		return secret
	case "err", "reason", "body", "message", "error":
		return text
	}
	return keep
}

// seed keys the pseudonyms; a new one each start.
var seed = maphash.MakeSeed()

// maxText bounds a text value on a line.
const maxText = 500

// Pseudonym is how a name appears in the log: "~" and 8 hex digits.
func Pseudonym(s string) string {
	if s == "" {
		return ""
	}
	// The top 32 bits with a 33rd set, in hex: always 9 digits, the first
	// a "1" that is dropped, so every pseudonym is 8 wide.
	full := strconv.FormatUint(maphash.String(seed, s)>>32|1<<32, 16)
	return "~" + full[1:]
}

// scrubAttr is the policy above for one attribute; ok is false when it is
// unchanged (the common case, which allocates nothing).
func scrubAttr(a slog.Attr) (slog.Attr, bool) {
	switch classOf(a.Key) {
	case pseudonymous:
		switch a.Value.Kind() {
		case slog.KindInt64, slog.KindUint64, slog.KindFloat64, slog.KindBool:
			return a, false
		}
		return slog.String(a.Key, Pseudonym(a.Value.String())), true
	case secret:
		return slog.String(a.Key, "[redacted]"), true
	case text:
		s := a.Value.String()
		r := redact(s)
		if len(r) > maxText {
			r = r[:maxText] + "…"
		}
		if r == s && a.Value.Kind() == slog.KindString {
			return a, false
		}
		return slog.String(a.Key, r), true
	}
	return a, false
}

// scrubHandler applies scrubAttr to every line before the JSON handler.
// Not the handler's ReplaceAttr: with one set, slog's JSON handler boxes
// and JSON-encodes the level on every line (a microsecond and four
// allocations a request, measured). A line with nothing to scrub, the
// request line among them, passes as it is: the check is a map lookup
// per attribute. Attributes added with With are scrubbed once, there.
type scrubHandler struct{ next slog.Handler }

func (h scrubHandler) Enabled(ctx context.Context, l slog.Level) bool { return h.next.Enabled(ctx, l) }

func (h scrubHandler) Handle(ctx context.Context, rec slog.Record) error {
	dirty := false
	rec.Attrs(func(a slog.Attr) bool {
		if _, ok := scrubDeep(a); ok {
			dirty = true
			return false
		}
		return true
	})
	if !dirty {
		return h.next.Handle(ctx, rec)
	}
	out := slog.NewRecord(rec.Time, rec.Level, rec.Message, rec.PC)
	rec.Attrs(func(a slog.Attr) bool {
		if b, ok := scrubDeep(a); ok {
			a = b
		}
		out.AddAttrs(a)
		return true
	})
	return h.next.Handle(ctx, out)
}

func (h scrubHandler) WithAttrs(as []slog.Attr) slog.Handler {
	clean := make([]slog.Attr, len(as))
	for i, a := range as {
		if b, ok := scrubDeep(a); ok {
			a = b
		}
		clean[i] = a
	}
	return scrubHandler{h.next.WithAttrs(clean)}
}

func (h scrubHandler) WithGroup(name string) slog.Handler {
	return scrubHandler{h.next.WithGroup(name)}
}

// scrubDeep is scrubAttr inside groups too.
func scrubDeep(a slog.Attr) (slog.Attr, bool) {
	if a.Value.Kind() != slog.KindGroup {
		return scrubAttr(a)
	}
	g := a.Value.Group()
	var out []slog.Attr
	for i, x := range g {
		if y, ok := scrubDeep(x); ok {
			if out == nil {
				out = append([]slog.Attr{}, g...)
			}
			out[i] = y
		}
	}
	if out == nil {
		return a, false
	}
	return slog.Attr{Key: a.Key, Value: slog.GroupValue(out...)}, true
}
