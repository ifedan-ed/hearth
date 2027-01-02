package imapjmap

import (
	"fmt"
	"io"
	"runtime"
	"sync/atomic"
)

// What a mail server may send is bounded here, whoever runs it: anyone
// may add a mailbox on a server of their own, and go-imap reads nested
// answers by calling itself and literals whole, neither with a limit.

const (
	// maxFrames is how deep the library may stand in calls of its own when
	// it asks for more to read. A level of a message's structure takes two
	// or three; mail servers stop at about a hundred levels.
	maxFrames = 1000
	// maxAnswers is the most one operation may receive: the headers of some
	// half a million messages.
	maxAnswers = 1 << 30
)

var errTooMuch = fmt.Errorf("the mail server sent more than Hearth takes at once: %w", io.ErrUnexpectedEOF)

// guard is given to go-imap as its DebugWriter: the one place that sees
// what is read after STARTTLS too, and is called from the very read, so
// the stack it stands on is the parser's. It keeps nothing of what it sees.
type guard struct{ got atomic.Int64 }

// reset begins a new operation.
func (g *guard) reset() { g.got.Store(0) }

func (g *guard) Write(p []byte) (int, error) {
	var pc [1]uintptr
	if runtime.Callers(maxFrames, pc[:]) > 0 {
		// Not an error: each of the thousands of calls above would wrap it
		// in a longer one. The reader's goroutine ends, and go-imap's
		// deferred clean-up closes the connection as if it broke off.
		runtime.Goexit()
	}
	if g.got.Add(int64(len(p))) > maxAnswers {
		return 0, errTooMuch
	}
	return len(p), nil
}
