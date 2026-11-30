package db_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"hearth/internal/db"
	"hearth/internal/testenv"
)

// TestCopilotChatMigration takes generated chats in the shape before the
// chat tree (one list of messages per chat) through the tree migration and
// back: every question becomes a run's prompt following the run before,
// every answer and tool message lands in its question's run, actions in
// the run that proposed them (a waiting one leaves its run waiting), the
// chat shows its last run, and nothing is lost either way.
func TestCopilotChatMigration(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := provider(t, pool, "_copilot_chat.sql")
	// Back to just before the tree, whatever came after it.
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := p.Up(ctx); err != nil {
			t.Errorf("migrate up again: %v", err)
		}
	})
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	var user int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('mig', 'x', decode(repeat('ef', 32), 'hex')) RETURNING id`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	// Three chats: plain turns; tool calls with a done and a waiting
	// action; an empty chat.
	const chats, turns = 3, 4
	for c := range chats {
		var chat int64
		if err := pool.QueryRow(ctx, `INSERT INTO copilot_chats (user_id, title) VALUES ($1, $2) RETURNING id`, user, fmt.Sprint("chat ", c)).Scan(&chat); err != nil {
			t.Fatal(err)
		}
		if c == 2 {
			continue
		}
		for n := range turns {
			exec(`INSERT INTO copilot_messages (chat_id, role, content) VALUES ($1, 'user', $2)`, chat, fmt.Sprintf("q%d.%d", c, n))
			if c == 1 && n >= 2 {
				call := fmt.Sprintf("call-%d", n)
				exec(`INSERT INTO copilot_messages (chat_id, role, tool_calls, model, first_ms) VALUES ($1, 'assistant', $2, 'm1', 120)`,
					chat, fmt.Sprintf(`[{"id":%q,"name":"create_task","args":"{}"}]`, call))
				state := "done"
				if n == turns-1 {
					state = "pending"
				}
				exec(`INSERT INTO copilot_actions (chat_id, tool_call_id, tool, args, summary, state) VALUES ($1, $2, 'create_task', '{}', 'A task', $3)`, chat, call, state)
				if state == "done" {
					exec(`INSERT INTO copilot_messages (chat_id, role, content, tool_call_id, tool_name) VALUES ($1, 'tool', 'Done.', $2, 'create_task')`, chat, call)
					exec(`INSERT INTO copilot_messages (chat_id, role, content, model) VALUES ($1, 'assistant', $2, 'm1')`, chat, fmt.Sprintf("a%d.%d", c, n))
				}
				continue
			}
			exec(`INSERT INTO copilot_messages (chat_id, role, content, model, first_ms) VALUES ($1, 'assistant', $2, 'm0', 90)`, chat, fmt.Sprintf("a%d.%d", c, n))
		}
	}
	count := func(sql string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, sql).Scan(&n); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return n
	}
	messages := count(`SELECT count(*) FROM copilot_messages`)

	if _, err := p.UpTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT count(*) FROM copilot_runs`); n != 2*turns {
		t.Fatalf("%d runs, want one per question (%d)", n, 2*turns)
	}
	if n := count(`SELECT count(*) FROM copilot_messages`); n != messages {
		t.Fatalf("%d messages after, %d before", n, messages)
	}
	if n := count(`SELECT count(*) FROM copilot_messages WHERE role <> 'user' AND run_id IS NULL`); n != 0 {
		t.Fatalf("%d answers in no run", n)
	}
	// Each question follows the run of the question before it, and the
	// run's answers sit between it and the next question.
	if n := count(`SELECT count(*) FROM copilot_messages q WHERE q.role = 'user' AND q.parent_run IS DISTINCT FROM
			(SELECT r.id FROM copilot_runs r JOIN copilot_messages p ON p.id = r.prompt_id
			 WHERE p.chat_id = q.chat_id AND p.role = 'user' AND p.id < q.id ORDER BY p.id DESC LIMIT 1)`); n != 0 {
		t.Fatalf("%d questions follow the wrong run", n)
	}
	if n := count(`SELECT count(*) FROM copilot_messages m JOIN copilot_runs r ON r.id = m.run_id
			WHERE m.id < r.prompt_id OR EXISTS (SELECT 1 FROM copilot_messages q WHERE q.chat_id = m.chat_id AND q.role = 'user' AND q.id > r.prompt_id AND q.id < m.id)`); n != 0 {
		t.Fatalf("%d answers in another question's run", n)
	}
	if n := count(`SELECT count(*) FROM copilot_actions a WHERE a.run_id IS NULL OR NOT EXISTS
			(SELECT 1 FROM copilot_messages m WHERE m.run_id = a.run_id AND m.tool_calls @> jsonb_build_array(jsonb_build_object('id', a.tool_call_id)))`); n != 0 {
		t.Fatalf("%d actions outside the run that proposed them", n)
	}
	if n := count(`SELECT count(*) FROM copilot_runs WHERE state = 'waiting'`); n != 1 {
		t.Fatalf("%d runs waiting, want the one with the pending action", n)
	}
	if n := count(`SELECT count(*) FROM copilot_runs WHERE model = '' OR first_ms IS NULL`); n != 0 {
		t.Fatalf("%d runs without their model or first-word time", n)
	}
	if n := count(`SELECT count(*) FROM copilot_chats c WHERE c.leaf_run IS DISTINCT FROM (SELECT max(id) FROM copilot_runs r WHERE r.chat_id = c.id)`); n != 0 {
		t.Fatalf("%d chats not showing their last run", n)
	}

	// And back: the same messages, the old shape.
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT count(*) FROM copilot_messages`); n != messages {
		t.Fatalf("%d messages after going back, %d before", n, messages)
	}
	if n := count(`SELECT count(*) FROM information_schema.tables WHERE table_name IN ('copilot_runs', 'copilot_folders', 'copilot_attachments')`); n != 0 {
		t.Fatalf("%d of the tree's tables left after going back", n)
	}
}

// provider is goose on the test database, and the version of the
// migration whose file name ends with suffix (its number moves when
// migrations land before it).
func provider(t *testing.T, pool *pgxpool.Pool, suffix string) (*goose.Provider, int64) {
	t.Helper()
	files, err := db.Migrations()
	if err != nil {
		t.Fatal(err)
	}
	conn := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() { conn.Close() })
	p, err := goose.NewProvider(goose.DialectPostgres, conn, files)
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range p.ListSources() {
		if strings.HasSuffix(src.Path, suffix) {
			return p, src.Version
		}
	}
	t.Fatalf("no %s migration", suffix)
	return nil, 0
}
