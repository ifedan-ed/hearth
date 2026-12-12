// Command hearth-dialin is Hearth's dial-in agent: it answers phone
// callers into Talk's meetings (docs/plans/talk-livekit.md, "Phone
// dial-in"; Hearth's side is internal/talk dialin.go).
//
// LiveKit's SIP service takes each call from the telephone provider and
// puts the caller alone in a waiting room, and the agent joins it: it asks
// for the meeting's PIN, sends what was keyed in to Hearth, knocks for
// the caller while they wait in the meeting's lobby, and once they are let
// in joins the meeting's call as them and carries the audio both ways
// (line.go). Hearth decides everything; the agent keeps no state beyond
// the calls going on, and a restart hangs up only those.
//
// A program of its own, in a Go module of its own, so LiveKit's SDK and
// its WebRTC stack stay out of Hearth's server. It runs beside LiveKit
// (deploy/docker-compose.yml, hearth-dialin), answering only its health
// check, on loopback.
package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

// waitRoomPrefix starts every waiting room's name (internal/talk
// dialin.go, DialRoomPrefix, and LiveKit's individual dispatch's "_").
const waitRoomPrefix = "hearth-dial_"

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	cfg, err := configFromEnv()
	if err != nil {
		log.Error(err.Error())
		os.Exit(2)
	}
	// `hearth-dialin healthcheck`: the image's health check (it has no
	// shell): the agent answers on its address.
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		res, err := (&http.Client{Timeout: 3 * time.Second}).Get("http://" + cfg.Listen + "/health")
		if err != nil || res.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		return
	}
	clips, err := LoadClips()
	if err != nil {
		log.Error("dialin: prompts not read", "err", err)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	a := &agent{cfg: cfg, clips: clips, log: log, ctx: ctx, calls: map[string]bool{}}
	go a.watch()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })
	srv := &http.Server{Addr: cfg.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	log.Info("dialin: listening", "addr", cfg.Listen)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Error("dialin: stopped", "err", err)
		os.Exit(1)
	}
	a.wg.Wait()
}

// agent answers callers: one session each, by waiting room.
type agent struct {
	cfg   Config
	clips Clips
	log   *slog.Logger
	ctx   context.Context
	wg    sync.WaitGroup

	mu    sync.Mutex
	calls map[string]bool
}

// watch looks for waiting rooms every second (LiveKit's room list) and
// starts a session for each new one. Asking LiveKit rather than being
// told by its webhooks keeps LiveKit's settings the same with dial-in or
// without, and a second's wait is lost in the call's first ring.
func (a *agent) watch() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-t.C:
		}
		rooms, err := a.cfg.waitingRooms(a.ctx)
		if err != nil {
			a.log.Warn("dialin: LiveKit's rooms not listed", "err", err)
			continue
		}
		for _, r := range rooms {
			a.start(r)
		}
	}
}

// start runs the session of a waiting room's caller, once per room.
func (a *agent) start(room string) {
	a.mu.Lock()
	if a.calls[room] {
		a.mu.Unlock()
		return
	}
	a.calls[room] = true
	a.mu.Unlock()
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer func() {
			a.mu.Lock()
			// Kept a while as done: a closed room may still be listed for
			// a moment, and must not be answered again.
			a.calls[room] = true
			a.mu.Unlock()
			time.AfterFunc(time.Minute, func() {
				a.mu.Lock()
				delete(a.calls, room)
				a.mu.Unlock()
			})
		}()
		log := a.log.With("room", room)
		l, c, err := openLine(a.cfg, room, a.clips, log)
		if err != nil {
			log.Warn("dialin: waiting room not joined", "err", err)
			_ = a.cfg.deleteRoom(context.WithoutCancel(a.ctx), room)
			return
		}
		defer l.close()
		log.Info("dialin: caller answered")
		(&Session{Caller: c, Line: l, Hearth: hearth{a.cfg}, Timing: Timings, Log: log}).Run(a.ctx)
		// Over for this caller however it ended: the waiting room is
		// closed, so a caller still on the line (the agent stopping) is
		// hung up on rather than left in silence, and the room leaves
		// LiveKit's list at once.
		l.Hangup(context.WithoutCancel(a.ctx))
		log.Info("dialin: call over")
	}()
}
