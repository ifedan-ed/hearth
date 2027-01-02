package comments_test

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"hearth/internal/comments"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	hmail "hearth/internal/mail"
	"hearth/internal/moderation"
	"hearth/internal/notifications"
	"hearth/internal/testenv"
)

// Threads one level deep, mentions only of readers and each told once,
// edits by the author only, resolving by the starter or an editor, and a
// thread's replies going with it.
func TestThreads(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	q := store.New(pool)
	user := func(name string) int64 {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ($1::text, 'x', sha256(convert_to($1::text, 'UTF8'))) RETURNING id`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ada, ben, cy := user("ada"), user("ben"), user("cy")
	none := moderation.Verdict{} // no moderation: posts
	readers := map[int64]bool{ada: true, ben: true}
	target := func(manage bool) comments.Target {
		return comments.Target{Kind: comments.KindRow, ID: 42, Title: "Row 42", Link: "/tables/1?row=42", CanManage: manage,
			MayRead: func(_ context.Context, id int64) (bool, error) { return readers[id], nil }}
	}
	s := comments.New(notifications.New(pool, events.NewHub(testenv.Valkey(t), slog.Default()), nil))
	told := func(id int64) int {
		var n int
		_ = pool.QueryRow(ctx, "SELECT count(*) FROM notifications WHERE user_id = $1", id).Scan(&n)
		return n
	}
	if _, _, err := s.Add(ctx, q, ada, "Ada", target(false), 0, "see @cy", []int64{cy}, none); err == nil {
		t.Fatal("a person who cannot read the row was mentioned")
	}
	first, after, err := s.Add(ctx, q, ada, "Ada", target(false), 0, "please check, @ben", []int64{ben, ben, ada}, none)
	if err != nil {
		t.Fatal(err)
	}
	after()
	if told(ben) != 1 || told(ada) != 0 {
		t.Fatalf("told ben %d, ada %d", told(ben), told(ada))
	}
	reply, _, err := s.Add(ctx, q, ben, "Ben", target(false), first.ID, "done", nil, none)
	if err != nil || reply.ParentID != first.ID {
		t.Fatalf("reply %+v %v", reply, err)
	}
	deeper, _, err := s.Add(ctx, q, ada, "Ada", target(false), reply.ID, "thanks", nil, none)
	if err != nil || deeper.ParentID != first.ID {
		t.Fatalf("a reply to a reply left the thread: %+v %v", deeper, err)
	}
	if _, err := s.Edit(ctx, q, ben, "Ben", target(true), first.ID, "changed", nil, none); err != fault.Forbidden {
		t.Fatalf("someone else's comment edited: %v", err)
	}
	if _, err := s.Edit(ctx, q, ada, "Ada", target(false), first.ID, "please check again, @ben", []int64{ben}, none); err != nil {
		t.Fatal(err)
	}
	if told(ben) != 1 {
		t.Fatal("an edit told an already mentioned person again")
	}
	// Somebody mentioned who has since lost the row stops no edit; a new
	// mention of them is still refused, and a release tells them nothing.
	readers[ben] = false
	if _, err := s.Edit(ctx, q, ada, "Ada", target(false), first.ID, "please check again, @ben", []int64{ben}, none); err != nil {
		t.Fatalf("an edit with a mention of somebody who left: %v", err)
	}
	if _, err := s.Edit(ctx, q, ada, "Ada", target(false), deeper.ID, "thanks @ben", []int64{ben}, none); err == nil {
		t.Fatal("a person who cannot read the row was mentioned in an edit")
	}
	readers[ben] = true
	waiting, _, err := s.Add(ctx, q, ada, "Ada", target(false), 0, "and this, @ben", []int64{ben}, moderation.Verdict{Action: moderation.Hold})
	if err != nil {
		t.Fatal(err)
	}
	readers[ben] = false
	if after, err = s.Release(ctx, q, target(true), waiting.ID); err != nil {
		t.Fatal(err)
	}
	after()
	if told(ben) != 1 {
		t.Fatal("a release told somebody who can no longer read the row")
	}
	readers[ben] = true
	if err := s.Delete(ctx, q, ada, target(false), waiting.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Resolve(ctx, q, ben, target(false), first.ID, true); err != fault.Forbidden {
		t.Fatalf("resolved by someone not its starter nor an editor: %v", err)
	}
	if err := s.Resolve(ctx, q, ben, target(true), reply.ID, true); err == nil {
		t.Fatal("a thread resolved at a reply")
	}
	if err := s.Resolve(ctx, q, ben, target(true), first.ID, true); err != nil {
		t.Fatal(err)
	}
	list, err := s.List(ctx, q, ada, target(false))
	if err != nil || len(list) != 3 || !list[0].Resolved || !list[0].Mine || list[0].Body != "please check again, @ben" || list[1].AuthorName != "ben" {
		t.Fatalf("list %+v %v", list, err)
	}
	if _, err := s.List(ctx, q, ada, comments.Target{Kind: comments.KindPage, ID: 42}); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, q, ada, target(false), first.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.List(ctx, q, ada, target(false)); len(list) != 0 {
		t.Fatalf("replies outlived their thread: %+v", list)
	}
	// Past the thousand a list holds, the latest are the ones shown.
	if _, err := pool.Exec(ctx, `INSERT INTO comments (kind, target_id, author_id, body) SELECT $1::text, 42, $2::bigint, n::text FROM generate_series(1, 1001) n`, comments.KindRow, ada); err != nil {
		t.Fatal(err)
	}
	if list, err := s.List(ctx, q, ada, target(false)); err != nil || len(list) != 1000 || list[0].Body != "2" || list[999].Body != "1001" {
		t.Fatalf("of 1001 comments: %d, %v", len(list), err)
	}
	// A new reply to a thread older than those brings the thread along.
	var oldest int64
	if err := pool.QueryRow(ctx, "SELECT min(id) FROM comments WHERE kind = $1 AND target_id = 42", comments.KindRow).Scan(&oldest); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Add(ctx, q, ben, "Ben", target(false), oldest, "late", nil, none); err != nil {
		t.Fatal(err)
	}
	if list, err := s.List(ctx, q, ada, target(false)); err != nil || len(list) != 1001 || list[0].ID != oldest || list[1000].ParentID != oldest {
		t.Fatalf("a late reply's thread: %d, %v", len(list), err)
	}
}

// A held comment is seen by its author and the managers only, tells the
// people it mentions when it is released, and a refused one is not
// written; reactions count once per person and kind.
func TestHeldAndReactions(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	q := store.New(pool)
	user := func(name string) int64 {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ($1::text, 'x', sha256(convert_to($1::text, 'UTF8'))) RETURNING id`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ada, ben, mo := user("ada"), user("ben"), user("mo")
	target := func(manage bool) comments.Target {
		return comments.Target{Kind: comments.KindPage, ID: 7, Title: "Page 7", Link: "/spaces/x/pages/7", CanManage: manage,
			MayRead: func(context.Context, int64) (bool, error) { return true, nil }}
	}
	s := comments.New(notifications.New(pool, events.NewHub(testenv.Valkey(t), slog.Default()), nil))
	told := func(id int64) int {
		var n int
		_ = pool.QueryRow(ctx, "SELECT count(*) FROM notifications WHERE user_id = $1", id).Scan(&n)
		return n
	}
	if _, _, err := s.Add(ctx, q, ada, "Ada", target(false), 0, "buy now", nil, moderation.Verdict{Action: moderation.Block, Category: moderation.Spam}); err == nil {
		t.Fatal("a refused comment was written")
	}
	hold := moderation.Verdict{Action: moderation.Hold, Category: moderation.Spam, Scores: moderation.Scores{moderation.Spam: 0.7}}
	c, after, err := s.Add(ctx, q, ada, "Ada", target(false), 0, "look, @ben", []int64{ben}, hold)
	if err != nil || !c.Held {
		t.Fatalf("held %+v %v", c, err)
	}
	after()
	if told(ben) != 0 {
		t.Fatal("a held comment's mention was told")
	}
	if l, _ := s.List(ctx, q, ben, target(false)); len(l) != 0 {
		t.Fatalf("a reader saw a held comment: %+v", l)
	}
	if l, _ := s.List(ctx, q, ada, target(false)); len(l) != 1 || !l[0].Held || l[0].Scores != nil {
		t.Fatalf("its author: %+v", l)
	}
	if l, _ := s.List(ctx, q, mo, target(true)); len(l) != 1 || l[0].Scores[moderation.Spam] != 0.7 {
		t.Fatalf("a manager: %+v", l)
	}
	if _, _, err := s.Add(ctx, q, ben, "Ben", target(false), c.ID, "reply", nil, moderation.Verdict{}); err != fault.NotFound {
		t.Fatalf("a reply to a held comment one cannot see: %v", err)
	}
	if err := s.React(ctx, q, ben, target(false), c.ID, "like", true); err != fault.NotFound {
		t.Fatalf("a reaction to a held comment one cannot see: %v", err)
	}
	if _, err := s.Release(ctx, q, target(false), c.ID); err != fault.Forbidden {
		t.Fatalf("released by a reader: %v", err)
	}
	tell, err := s.Release(ctx, q, target(true), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	tell()
	if told(ben) != 1 {
		t.Fatal("the released comment's mention was not told")
	}
	if _, err := s.Release(ctx, q, target(true), c.ID); err == nil {
		t.Fatal("released twice")
	}
	for _, who := range []int64{ada, ben, ben} {
		if err := s.React(ctx, q, who, target(false), c.ID, "like", true); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.React(ctx, q, ben, target(false), c.ID, "shrug", true); err == nil {
		t.Fatal("an unknown reaction was kept")
	}
	l, _ := s.List(ctx, q, ben, target(false))
	if len(l) != 1 || l[0].Held || len(l[0].Reactions) != 1 || l[0].Reactions[0].Count != 2 || !l[0].Reactions[0].Mine {
		t.Fatalf("after release: %+v", l)
	}
	if err := s.React(ctx, q, ben, target(false), c.ID, "like", false); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.List(ctx, q, ben, target(false)); l[0].Reactions[0].Count != 1 || l[0].Reactions[0].Mine {
		t.Fatalf("taken back: %+v", l[0].Reactions)
	}
	// An edit that the model holds puts the comment aside again.
	if _, err := s.Edit(ctx, q, ada, "Ada", target(false), c.ID, "look again", nil, hold); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.List(ctx, q, ben, target(false)); len(l) != 0 {
		t.Fatal("an edit held for review stayed shown")
	}
}

// mails hands over what notifications would mail.
type mails chan hmail.Message

func (mails) Enabled() bool { return true }
func (m mails) Send(_ context.Context, msg hmail.Message) error {
	m <- msg
	return nil
}

// A comment written in Markdown is kept as written, and the mention it
// carries is told, in Hearth and by mail, in plain words: who, where and
// the link, with none of its text or marks.
func TestMarkdownIsToldInWords(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	q := store.New(pool)
	user := func(name string) int64 {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, webauthn_handle) VALUES ($1::text, $1::text || '@example.org', 'x', sha256(convert_to($1::text, 'UTF8'))) RETURNING id`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ada, ben := user("ada"), user("ben")
	target := comments.Target{Kind: comments.KindPage, ID: 9, Title: "Saturday picnic", Link: "/spaces/crew/pages/9",
		MayRead: func(context.Context, int64) (bool, error) { return true, nil }}
	notes := notifications.New(pool, events.NewHub(testenv.Valkey(t), slog.Default()), nil)
	sent := make(mails, 1)
	notes.SetMail(sent, "https://hearth.example", slog.Default())
	s := comments.New(notes)
	const body = "**@ben** see [the list](https://example.org/a_b):\n\n- `cake`\n> *soon*"
	c, after, err := s.Add(ctx, q, ada, "Ada", target, 0, body, []int64{ben}, moderation.Verdict{})
	if err != nil {
		t.Fatal(err)
	}
	after()
	if c.Body != body {
		t.Fatalf("stored %q", c.Body)
	}
	const want = "Ada mentioned you in Saturday picnic"
	var subject string
	if err := pool.QueryRow(ctx, "SELECT subject FROM notifications WHERE user_id = $1", ben).Scan(&subject); err != nil || subject != want {
		t.Fatalf("told %q (%v)", subject, err)
	}
	select {
	case m := <-sent:
		if m.Subject != want || !strings.Contains(m.Text, want) || !strings.Contains(m.Text, "https://hearth.example/spaces/crew/pages/9") {
			t.Fatalf("mailed %q: %s", m.Subject, m.Text)
		}
		for _, mark := range []string{"**", "](", "`", "@ben", "cake"} {
			if strings.Contains(m.Text, mark) || strings.Contains(m.Subject, mark) {
				t.Errorf("the mail holds %q: %s", mark, m.Text)
			}
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no mail")
	}
}
