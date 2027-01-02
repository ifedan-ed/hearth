package imapjmap

import (
	"context"
	"time"

	"github.com/emersion/go-imap/v2/imapclient"

	"hearth/internal/jmap"
)

// How the connector notices changes without being asked: IDLE on the
// Inbox, where nearly all new mail lands, on a connection of its own; and
// a sweep of the other cached folders every minute (one STATUS each), for
// mail rules filed elsewhere and changes made by other clients.
const (
	sweepEvery = 60 * time.Second
	// idleFor restarts IDLE before the 30 minutes after which servers may
	// drop an idle client (RFC 2177).
	idleFor = 25 * time.Minute
	// checkWithin ends a check of the server that stopped in the middle of
	// an answer: the mailbox is locked meanwhile. Long, as the first reading
	// of a large folder is one answer.
	checkWithin = 15 * time.Minute
)

// Watch follows the account until ctx ends or the IDLE connection fails.
// Each time something changed it brings the cache up to date (so the
// change log has it) and calls onChange with the new states.
func (c *Conn) Watch(ctx context.Context, types []string, onChange func(jmap.StateChange)) error {
	// The Inbox is cached first, so states handed out from now on have a
	// baseline that new mail is measured against.
	if err := c.lock(ctx); err != nil {
		return err
	}
	first, done := context.WithTimeout(ctx, checkWithin)
	err := c.listFolders(first, false)
	var inbox *folder
	if err == nil {
		if inbox = c.acct.folderByRole("inbox"); inbox != nil {
			err = c.ensure(first, inbox)
		}
	}
	done()
	c.unlock()
	if err != nil {
		return err
	}
	if inbox == nil {
		return jmap.ErrNoPush
	}

	poke := make(chan struct{}, 1)
	signal := func() {
		select {
		case poke <- struct{}{}:
		default:
		}
	}
	l, err := c.dialIMAP(ctx, &imapclient.UnilateralDataHandler{
		Expunge: func(uint32) { signal() },
		Mailbox: func(d *imapclient.UnilateralDataMailbox) {
			if d.NumMessages != nil {
				signal()
			}
		},
		Fetch: func(*imapclient.FetchMessageData) { signal() },
	})
	if err != nil {
		return err
	}
	defer l.logout()
	if _, err := l.selectFolder(inbox.name); err != nil {
		return err
	}
	canIdle := l.caps.Has("IDLE")
	if err := c.lock(ctx); err != nil {
		return err
	}
	last := c.currentStates()
	c.unlock()
	check := func(all bool) {
		if err = c.lock(ctx); err != nil {
			return
		}
		in, done := context.WithTimeout(ctx, checkWithin)
		if all {
			err = c.refreshLoaded(in)
		} else {
			inbox.dirty = true
			err = c.ensure(in, inbox)
		}
		done()
		now := c.currentStates()
		c.unlock()
		if err == nil && now != last {
			last = now
			onChange(jmap.StateChange{c.account: {"Email": now.email, "Thread": now.email, "Mailbox": now.mailbox}})
		}
	}
	sweep := time.NewTicker(sweepEvery)
	defer sweep.Stop()
	for {
		var idle *imapclient.IdleCommand
		if canIdle {
			idle, err = l.c.Idle()
			if err != nil {
				return err
			}
		}
		wait := idleFor
		if !canIdle {
			// Without IDLE the server only tells about changes in answer
			// to a command: a NOOP every 20 seconds asks.
			wait = 20 * time.Second
		}
		restart := time.NewTimer(wait)
		var reason int // 0 poke, 1 sweep, 2 restart
		select {
		case <-ctx.Done():
			restart.Stop()
			// End IDLE properly (DONE, then its tagged answer) so the
			// deferred LOGOUT is a command the server can take.
			if idle != nil {
				_ = l.raw.SetDeadline(time.Now().Add(logoutWait))
				if idle.Close() == nil {
					_ = idle.Wait()
				}
			}
			return ctx.Err()
		case <-l.c.Closed():
			restart.Stop()
			return errIdleClosed
		case <-poke:
		case <-sweep.C:
			reason = 1
		case <-restart.C:
			reason = 2
		}
		restart.Stop()
		if idle != nil {
			if err := idle.Close(); err != nil {
				return err
			}
			if err := idle.Wait(); err != nil {
				return err
			}
		} else if err := l.c.Noop().Wait(); err != nil {
			return err
		}
		switch {
		case reason == 0, reason == 2 && !canIdle:
			check(false)
		case reason == 1:
			check(true)
		}
		if err != nil && ctx.Err() == nil {
			return err
		}
	}
}

// logoutWait bounds how long ending a session politely may take: a
// server that does not answer must not hold up a shutdown.
const logoutWait = 5 * time.Second

// logout ends the watch connection as a client should: LOGOUT, then the
// socket. Dropping the socket mid-session instead is what servers see when
// a client crashes; some (GreenMail before 2.1.15) spin on such a socket
// for good, and the rest keep the session until their own timeout.
func (l *link) logout() {
	_ = l.raw.SetDeadline(time.Now().Add(logoutWait))
	_ = l.c.Logout().Wait()
	_ = l.c.Close()
}

type errString string

func (e errString) Error() string { return string(e) }

const errIdleClosed = errString("the IMAP server closed the IDLE connection")

type states struct{ email, mailbox string }

// currentStates is read with the connection locked.
func (c *Conn) currentStates() states {
	return states{stateString(c.tag, c.acct.seq), stateString(c.tag, c.acct.mboxSeq)}
}
