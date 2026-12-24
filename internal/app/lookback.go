package app

import (
	"context"
	"net/http"
	"time"

	"hearth/internal/httpapi"
)

// lookBackGate stands before every route of a copy for looking back: what
// httpapi.LookBackServes does not name is refused, whatever serves it.
func lookBackGate(mux *http.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := mux.Handler(r); !httpapi.LookBackServes(r.Method, pattern) {
			httpapi.LookBackRefuse(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// SealAudit gives the audit log's new entries their place in its chain
// every minute until ctx ends: a copy runs no jobs, and who looked at what
// in it is sealed as everything before was.
func (a *App) SealAudit(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := a.ReadAudit.Chain().Seal(ctx); err != nil {
				a.Log.ErrorContext(ctx, "audit log: new entries not sealed", "err", err)
			}
		}
	}
}
