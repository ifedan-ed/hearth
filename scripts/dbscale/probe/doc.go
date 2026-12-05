// Package probe measures database changes on a filled test database: the
// statement or layout as it was against the one a branch brings, in one
// run, by the real migrations (docs/performance.md, "The database, second
// pass", holds what it printed).
//
// It is not part of the suite: its file carries the build tag dbprobe, so
// an ordinary `go test ./...` compiles nothing here. Run it against
// scripts/test.sh's throwaway Postgres, on a test machine and never this
// server (it fills a few gigabytes and keeps the processors busy):
//
//	x86run go-test WORKTREE ./scripts/dbscale/probe -tags dbprobe -run TestProbe -v -timeout 60m
//
// What scripts/dbscale/run.sh does for a statement people wait on (pgbench
// over the scale fill), this does for what changes with a migration: it
// stops the schema at the migration before the change, fills it, measures,
// lets the migrations run (timing each: on a table of that size, that is
// how long its lock is held), and measures again.
package probe
