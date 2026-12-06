package mail

import (
	"context"
	"sync"
)

// Later runs what a signed-out request causes after the request has been
// answered: finding the account, writing the link, sending the mail. The
// answer then takes the same time whether or not the address has an
// account, so its timing tells a stranger nothing (a reset, an account
// asked for on the sign-in page). Wait lets a shutdown, and the tests,
// see the work through.
type Later struct{ wg sync.WaitGroup }

// Go runs f apart from the request: its context keeps the request's
// values and loses its cancellation.
func (l *Later) Go(ctx context.Context, f func(ctx context.Context)) {
	ctx = context.WithoutCancel(ctx)
	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		f(ctx)
	}()
}

// Wait returns when everything started with Go has finished.
func (l *Later) Wait() { l.wg.Wait() }
