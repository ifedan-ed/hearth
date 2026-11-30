package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"

	"hearth/scripts/copilot-eval/run"
)

func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

// Thresholds are a run's floors: the least each category may score
// ("all.recall10": 0.25), and the leaks allowed (always 0).
type Thresholds struct {
	Floors map[string]float64 `json:"floors"`
	Leaks  int                `json:"leaks"`
}

// check fails when a run scores under its floors or leaks.
func check(args []string) error {
	fs := flag.NewFlagSet("check", flag.ExitOnError)
	tf := fs.String("thresholds", "", "the floors file")
	_ = fs.Parse(args)
	if fs.NArg() != 1 || *tf == "" {
		return fmt.Errorf("usage: copilot-eval check -thresholds FILE RUN")
	}
	r, err := run.ReadRun(fs.Arg(0))
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(*tf)
	if err != nil {
		return err
	}
	var t Thresholds
	if err := json.Unmarshal(raw, &t); err != nil {
		return err
	}
	var bad []string
	for key, floor := range t.Floors {
		cat, metric, _ := strings.Cut(key, ".")
		s := r.Summary[cat]
		got := map[string]float64{"recall10": s.Recall10, "mrr": s.MRR, "ndcg10": s.NDCG10, "facts": s.Facts}[metric]
		if got < floor {
			bad = append(bad, fmt.Sprintf("%s is %.3f, under its floor %.3f", key, got, floor))
		}
	}
	if l := r.Summary["permission"].Leaks; l > t.Leaks {
		bad = append(bad, fmt.Sprintf("%d leaks in the permission probes", l))
	}
	if len(bad) > 0 {
		return fmt.Errorf("the evaluation fell: %s", strings.Join(bad, "; "))
	}
	fmt.Println("the evaluation holds its floors")
	return nil
}

// seedChat writes a long chat straight into a test database, for the
// speed spec's "a chat of 500 messages opens" (sending 500 messages
// through the stand-in would take minutes). Only a test database: the
// address must be on localhost.
func seedChat(args []string) error {
	fs := flag.NewFlagSet("seed-chat", flag.ExitOnError)
	db := fs.String("db", "", "the test database")
	user := fs.String("user", "", "whose chat")
	n := fs.Int("messages", 500, "how many messages")
	_ = fs.Parse(args)
	if !strings.Contains(*db, "@127.0.0.1:") && !strings.Contains(*db, "@localhost:") && !strings.Contains(*db, "@postgres:") {
		return fmt.Errorf("seed-chat writes to test databases only")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, *db)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	var chat int64
	err = conn.QueryRow(ctx, `INSERT INTO copilot_chats (user_id, title) SELECT id, 'A long chat' FROM users WHERE username = $1 RETURNING id`, *user).Scan(&chat)
	if err != nil {
		return err
	}
	// The chat is a tree (migration 41): each question follows the run
	// before it, each answer belongs to its question's run, and the chat
	// shows the last run. One statement per turn, in one batch.
	b := &pgx.Batch{}
	for t := range (*n + 1) / 2 {
		q := fmt.Sprintf("Question %d: what changed in the stock levels this week, and which bins need a recount?", t+1)
		a := fmt.Sprintf("Answer %d. Stock moved mostly in the stores at Fenwick works: **bins A03 and C11** need a recount, and the returns cage was cleared. "+
			"Nothing else stands out this week; the weekly export has the details.", t+1)
		if 2*t+1 == *n-1 {
			a = "The last answer of the long chat."
		}
		answer := 2*t+1 < *n
		b.Queue(`WITH q AS (INSERT INTO copilot_messages (chat_id, role, content, parent_run)
				SELECT $1, 'user', $2, (SELECT leaf_run FROM copilot_chats WHERE id = $1) RETURNING id),
			r AS (INSERT INTO copilot_runs (chat_id, prompt_id, model, state) SELECT $1, q.id, 'standin', 'done' FROM q RETURNING id),
			m AS (INSERT INTO copilot_messages (chat_id, run_id, role, content, model) SELECT $1, r.id, 'assistant', $3, 'standin' FROM r WHERE $4)
			UPDATE copilot_chats SET leaf_run = (SELECT id FROM r) WHERE id = $1`, chat, q, a, answer)
	}
	if err := conn.SendBatch(ctx, b).Close(); err != nil {
		return err
	}
	fmt.Println(chat)
	return nil
}
