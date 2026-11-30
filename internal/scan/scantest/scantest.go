// Package scantest is a clamd for tests that can be switched off and on,
// as a clamd container stops and starts: while off it refuses every
// connection. It either answers itself (PING, VERSION and INSTREAM, which
// finds the EICAR test string, and LimitsMarker as clamd's "limits hit")
// or passes connections to a real clamd. It counts the streams it is sent,
// so a test can prove a verdict came from memory, and its signature
// database number can be raised, as a signature update does.
// Used by the files tests and, through scripts/clamd-standin, by the
// browser tests.
package scantest

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
)

// EICAR is the standard antivirus test file: harmless, and found by every
// scanner on purpose.
const EICAR = `X5O!P%@AP[4\PZX54(P^)7CC)7}$EICAR-STANDARD-ANTIVIRUS-TEST-FILE!$H+H*`

// LimitsMarker in a stream makes the answering stand-in reply as clamd
// does with AlertExceedsMax on when a file hits one of its scan limits.
const LimitsMarker = "HEARTH-TEST-SCAN-LIMITS-EXCEEDED"

// Clamd is the switchable clamd.
type Clamd struct {
	ln       net.Listener
	upstream string
	on       atomic.Bool
	streams  atomic.Int64
	db       atomic.Int64
	// extra are signatures added since start (AddSignature), as a
	// signature update brings: name to pattern.
	mu    sync.Mutex
	extra map[string]string
}

// Listen starts one on addr ("127.0.0.1:0" for any port). upstream is a
// real clamd's address to pass connections to, or "" to answer itself.
func Listen(addr, upstream string) (*Clamd, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	c := &Clamd{ln: ln, upstream: upstream}
	c.on.Store(true)
	c.db.Store(1)
	go c.serve()
	return c, nil
}

// Addr is where it listens.
func (c *Clamd) Addr() string { return c.ln.Addr().String() }

// Set switches it on or off.
func (c *Clamd) Set(on bool) { c.on.Store(on) }

// Streams is how many scans it has been asked for: INSTREAM streams sent
// to their end (a stream the client ended without asking for a verdict
// is not a scan; clamd discards it).
func (c *Clamd) Streams() int64 { return c.streams.Load() }

// SetDB sets the signature database number VERSION reports (answering
// itself only): a higher one is a signature update.
func (c *Clamd) SetDB(n int) { c.db.Store(int64(n)) }

// AddSignature makes the answering stand-in find pattern, named name,
// as a new signature does (raise the database with SetDB alongside).
func (c *Clamd) AddSignature(name, pattern string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.extra == nil {
		c.extra = map[string]string{}
	}
	c.extra[name] = pattern
}

func (c *Clamd) signatures() map[string]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]string{"Eicar-Test-Signature": EICAR}
	for k, v := range c.extra {
		out[k] = v
	}
	return out
}

// Close stops it.
func (c *Clamd) Close() error { return c.ln.Close() }

func (c *Clamd) serve() {
	for {
		conn, err := c.ln.Accept()
		if err != nil {
			return
		}
		if !c.on.Load() {
			conn.Close()
			continue
		}
		if c.upstream != "" {
			go c.relay(conn, c.upstream)
		} else {
			go c.answer(conn)
		}
	}
}

// relay passes a connection to the real clamd, counting scans.
func (c *Clamd) relay(conn net.Conn, upstream string) {
	defer conn.Close()
	up, err := net.Dial("tcp", upstream)
	if err != nil {
		return
	}
	defer up.Close()
	br := bufio.NewReader(conn)
	cmd, err := br.ReadString(0)
	if err != nil {
		return
	}
	if _, err := io.WriteString(up, cmd); err != nil {
		return
	}
	go func() {
		if cmd != "zINSTREAM\x00" {
			_, _ = io.Copy(up, br)
			return
		}
		// Pass the chunks on, counting a stream sent to its end.
		var hdr [4]byte
		for {
			if _, err := io.ReadFull(br, hdr[:]); err != nil {
				return
			}
			n := binary.BigEndian.Uint32(hdr[:])
			if _, err := up.Write(hdr[:]); err != nil {
				return
			}
			if n == 0 {
				c.streams.Add(1)
				return
			}
			if _, err := io.CopyN(up, br, int64(n)); err != nil {
				return
			}
		}
	}()
	_, _ = io.Copy(conn, up)
}

// answer speaks just enough of clamd's protocol. INSTREAM looks for EICAR
// across chunk borders while reading, holding no more than one chunk and
// the string's length.
func (c *Clamd) answer(conn net.Conn) {
	defer conn.Close()
	br := bufio.NewReader(conn)
	cmd, err := br.ReadString(0)
	if err != nil {
		return
	}
	switch cmd {
	case "zPING\x00":
		_, _ = conn.Write([]byte("PONG\x00"))
	case "zVERSION\x00":
		_, _ = fmt.Fprintf(conn, "ClamAV stand-in/%d/Tue Nov 24 06:27:44 2026\x00", c.db.Load())
	case "zINSTREAM\x00":
		sigs := c.signatures()
		longest := len(LimitsMarker)
		for _, p := range sigs {
			longest = max(longest, len(p))
		}
		found, limits := "", false
		var tail []byte
		for {
			var n uint32
			if binary.Read(br, binary.BigEndian, &n) != nil {
				return
			}
			if n == 0 {
				c.streams.Add(1)
				break
			}
			chunk := make([]byte, n)
			if _, err := io.ReadFull(br, chunk); err != nil {
				return
			}
			buf := append(tail, chunk...)
			for name, p := range sigs {
				if found == "" && bytes.Contains(buf, []byte(p)) {
					found = name
				}
			}
			limits = limits || bytes.Contains(buf, []byte(LimitsMarker))
			tail = append([]byte(nil), buf[max(0, len(buf)-longest):]...)
		}
		ans := "stream: OK\x00"
		switch {
		case found != "":
			ans = "stream: " + found + " FOUND\x00"
		case limits:
			ans = "stream: Heuristics.Limits.Exceeded.MaxFileSize FOUND\x00"
		}
		_, _ = conn.Write([]byte(ans))
	}
}
