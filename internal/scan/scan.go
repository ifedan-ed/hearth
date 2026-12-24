// Package scan checks files for viruses with ClamAV's daemon, clamd, over
// its INSTREAM protocol on TCP: the file is streamed to clamd in chunks and
// clamd answers with a verdict. Nothing is written to disk on either side.
//
// Off when no address is configured (CLAMAV_ADDRESS); callers then accept
// files unscanned, as decided by the deployment, never by a fallback here.
//
// How many scans run at once is clamd's own MaxThreads (deploy/clamav),
// not a queue here: clamd spools each stream to disk and takes a thread
// only for the scan itself, so slow uploads hold nothing and the threads
// bound clamd's memory for every client (the importer runs as its own
// process). Watch (watch.go) keeps track of whether clamd answers.
package scan

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"hearth/internal/netguard"
)

// Status is clamd's verdict on a file.
type Status int

const (
	// Clean: nothing found.
	Clean Status = iota + 1
	// Infected: a signature matched; Result.Signature names it.
	Infected
	// TooLarge: the file is longer than clamd's StreamMaxLength, so it was
	// not (fully) scanned. The caller decides what that means.
	TooLarge
	// LimitsHit: clamd stopped at one of its own limits inside the file
	// (archive depth or count, file or scan size, scan time) and found
	// nothing in what it did read. It says so only with AlertExceedsMax on
	// (deploy/clamav), as a "Heuristics.Limits.Exceeded..." finding; with
	// HeuristicScanPrecedence off (clamd's default) a real signature found
	// anywhere in the file is reported instead, so this never hides one.
	LimitsHit
)

func (s Status) String() string {
	switch s {
	case Clean:
		return "clean"
	case Infected:
		return "infected"
	case TooLarge:
		return "too large"
	case LimitsHit:
		return "limits hit"
	}
	return "unknown"
}

// Result is one scan's outcome.
type Result struct {
	Status Status
	// Signature names the finding (Infected) or the limit (LimitsHit).
	Signature string
}

// limitsPrefix starts the name clamd gives a file whose scan stopped at
// one of its limits when AlertExceedsMax is on: a heuristic, not a virus.
const limitsPrefix = "Heuristics.Limits.Exceeded"

// chunkSize is how much is sent per INSTREAM chunk: large enough to keep
// the round trips few, small next to clamd's buffers.
const chunkSize = 256 << 10

// Scanner talks to one clamd.
type Scanner struct {
	addr    string
	timeout time.Duration
	dial    func(ctx context.Context, network, addr string) (net.Conn, error)
}

// New makes a Scanner for clamd at addr (host:port). timeout is how long
// clamd may stay silent: to take a chunk, to give its verdict, to answer
// a command; zero means 2 minutes.
func New(addr string, timeout time.Duration) *Scanner {
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	d := netguard.Dialer(10 * time.Second)
	return &Scanner{addr: addr, timeout: timeout, dial: d.DialContext}
}

// command opens a connection, sends a z-prefixed (NUL-terminated) command
// and returns the connection, which must answer within the timeout or by
// ctx's deadline, whichever comes first (a short PING must not hang for a
// whole scan's time while clamd reloads).
func (s *Scanner) command(ctx context.Context, cmd string) (net.Conn, error) {
	conn, err := s.dial(ctx, "tcp", s.addr)
	if err != nil {
		return nil, fmt.Errorf("clamd: %w", err)
	}
	deadline := time.Now().Add(s.timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	if _, err := io.WriteString(conn, "z"+cmd+"\x00"); err != nil {
		conn.Close()
		return nil, fmt.Errorf("clamd: %w", err)
	}
	return conn, nil
}

// reply reads clamd's NUL-terminated answer.
func reply(conn net.Conn) (string, error) {
	line, err := bufio.NewReader(conn).ReadString(0)
	if err != nil && !(errors.Is(err, io.EOF) && line != "") {
		return "", fmt.Errorf("clamd: %w", err)
	}
	return strings.TrimRight(line, "\x00\n"), nil
}

// Ping checks clamd answers.
func (s *Scanner) Ping(ctx context.Context) error {
	conn, err := s.command(ctx, "PING")
	if err != nil {
		return err
	}
	defer conn.Close()
	r, err := reply(conn)
	if err != nil {
		return err
	}
	if r != "PONG" {
		return fmt.Errorf("clamd: PING answered %q", r)
	}
	return nil
}

// Version is clamd's version and signature database date.
func (s *Scanner) Version(ctx context.Context) (string, error) {
	conn, err := s.command(ctx, "VERSION")
	if err != nil {
		return "", err
	}
	defer conn.Close()
	return reply(conn)
}

// DBVersion is the number of clamd's loaded signature database: the
// middle field of its VERSION answer ("ClamAV 1.4.3/27467/Tue Nov 24
// 08:12:00 2026"), which grows with every daily update. A verdict is given
// under one number; a newer one means newer signatures (rescans).
func (s *Scanner) DBVersion(ctx context.Context) (int, error) {
	v, err := s.Version(ctx)
	if err != nil {
		return 0, err
	}
	return ParseDBVersion(v)
}

// ParseDBVersion reads the database number out of a VERSION answer.
func ParseDBVersion(v string) (int, error) {
	parts := strings.Split(v, "/")
	if len(parts) < 2 {
		return 0, fmt.Errorf("clamd: no database version in %q", v)
	}
	n, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("clamd: no database version in %q", v)
	}
	return n, nil
}

// Scan streams r to clamd and returns its verdict. An error means no
// verdict (clamd unreachable, a timeout, a broken answer), never "clean".
//
// The timeout is for clamd's silence, not for the whole scan: each chunk
// must be taken, and the verdict must come, within it. A scan alongside an
// upload lasts as long as the upload, which may be many minutes for a
// large file on a slow line; a limit on the total refused every such
// upload. The caller's context still ends it at any time.
func (s *Scanner) Scan(ctx context.Context, r io.Reader) (Result, error) {
	conn, err := s.command(ctx, "INSTREAM")
	if err != nil {
		return Result{}, err
	}
	defer conn.Close()
	// Cancelling the context closes the connection, ending a blocked write.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	buf := make([]byte, 4+chunkSize)
	for {
		n, rerr := io.ReadFull(r, buf[4:])
		if n > 0 {
			binary.BigEndian.PutUint32(buf[:4], uint32(n))
			_ = conn.SetDeadline(time.Now().Add(s.timeout))
			if _, err := conn.Write(buf[:4+n]); err != nil {
				// clamd closes the stream once it is over its limit; its
				// answer says so.
				if ans, rerr2 := reply(conn); rerr2 == nil && ans != "" {
					return parse(ans)
				}
				return Result{}, fmt.Errorf("clamd: %w", err)
			}
		}
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			break
		}
		if rerr != nil {
			return Result{}, rerr
		}
	}
	// The verdict: clamd's queue (MaxThreads busy) and its scan
	// (MaxScanTime) both come before it.
	_ = conn.SetDeadline(time.Now().Add(s.timeout))
	if _, err := conn.Write([]byte{0, 0, 0, 0}); err != nil {
		if ans, rerr := reply(conn); rerr == nil && ans != "" {
			return parse(ans)
		}
		return Result{}, fmt.Errorf("clamd: %w", err)
	}
	ans, err := reply(conn)
	if err != nil {
		return Result{}, err
	}
	return parse(ans)
}

// parse reads an INSTREAM answer: "stream: OK", "stream: <Name> FOUND" or
// an error such as "INSTREAM size limit exceeded. ERROR".
func parse(ans string) (Result, error) {
	switch {
	case strings.HasSuffix(ans, " OK"):
		return Result{Status: Clean}, nil
	case strings.HasSuffix(ans, " FOUND"):
		sig := strings.TrimSuffix(strings.TrimPrefix(ans, "stream: "), " FOUND")
		if strings.HasPrefix(sig, limitsPrefix) {
			return Result{Status: LimitsHit, Signature: sig}, nil
		}
		return Result{Status: Infected, Signature: sig}, nil
	case strings.Contains(ans, "size limit exceeded"):
		return Result{Status: TooLarge}, nil
	}
	return Result{}, fmt.Errorf("clamd: %s", ans)
}
