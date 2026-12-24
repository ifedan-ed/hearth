# Your first app

This page builds a small app from an empty branch to a page in the
launcher: Quotes, one list of quotes that everyone with an account reads
and adds to. It has a table, a few API routes, a screen, tests and a page
in the manual, which is what every app in Hearth has. Follow it once as
it stands, then do the same with your own idea.

You need Hearth running from source first:
[Building from source](building.md#running-from-source). Every command
here runs from the top of the repository, in the shell where the test
services were started (it holds their addresses). The example is for
learning; Quotes itself is not wanted in Hearth.

## Starting a branch

```sh
git switch -c quotes
```

## The table

A change to the database is a migration, a numbered file that runs once
on every server. A real app takes the number after the last one:

```sh
ls internal/db/migrations | tail -n 1
```

This example takes 00999, which stays free. Create `internal/db/migrations/00999_quotes.sql`:

```sql
-- +goose Up
-- Quotes (internal/quotes): one list of quotes for everyone in this
-- Hearth. A quote stays when the account that added it is deleted.
CREATE TABLE quotes (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    text       text NOT NULL CHECK (length(text) BETWEEN 1 AND 500),
    said_by    text NOT NULL DEFAULT '' CHECK (length(said_by) <= 120),
    added_by   bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX quotes_added_by ON quotes (added_by) WHERE added_by IS NOT NULL;

-- +goose Down
DROP TABLE quotes;
```

- The limits are in the table as well as in the API, so no other way in
  can break them.
- `added_by` is empty after the account is deleted: the quote stays. An
  app that keeps private things uses `ON DELETE CASCADE` instead.
- Every foreign key needs an index that starts with its column; a test
  fails without one.
- The release before yours goes on working while your migration runs. A
  new table is always safe. Dropping, renaming or tightening something
  that exists is not: it takes two releases.

If somebody else's migration takes your number before yours is merged,
yours is renumbered then. That is nothing to worry about.

## The queries

Create `internal/db/queries/quotes.sql`:

```sql
-- Quotes (internal/quotes).

-- A page of the list, newest first: the quotes older than before.
-- name: Quotes :many
SELECT * FROM quotes WHERE id < sqlc.arg(before)::bigint ORDER BY id DESC LIMIT sqlc.arg(lim)::int;

-- name: AddQuote :one
INSERT INTO quotes (text, said_by, added_by) VALUES ($1, $2, $3) RETURNING *;

-- name: QuoteAddedBy :one
SELECT added_by FROM quotes WHERE id = $1;

-- name: DeleteQuote :exec
DELETE FROM quotes WHERE id = $1;
```

Hearth writes its SQL by hand and generates the Go around it with sqlc
(install it once with
`go install github.com/sqlc-dev/sqlc/cmd/sqlc@v1.27.0`):

```sh
sqlc generate
```

It writes `internal/db/store/quotes.sql.go` and adds the row's type to
`internal/db/store/models.go`. Generated files are committed, never
edited.

## The rules

What an app allows is decided in its own package, not in the screen and
not in the routes. Create `internal/quotes/quotes.go`:

```go
// Package quotes is Hearth's Quotes: one list of quotes that everyone
// with an account here reads and adds to. A quote is removed by the
// person who added it, or by an admin; that rule lives here, in Remove,
// and nowhere else.
package quotes

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// pageSize is how many quotes one page of the list or a search holds.
const pageSize = 50

// Refusals Quotes gives.
var (
	ErrEmpty    = fault.Invalid("empty_quote", "Write the quote first")
	ErrNotYours = fault.New(403, "not_your_quote", "Only the person who added a quote can remove it")
)

// Actor is who acts: the signed-in person.
type Actor struct {
	ID    int64
	Admin bool
}

// Quote is one quote as the person asking sees it.
type Quote struct {
	ID        int64     `json:"id"`
	Text      string    `json:"text"`
	SaidBy    string    `json:"saidBy,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	// CanRemove: this person may remove it (the screen shows the button
	// only then; Remove checks again).
	CanRemove bool `json:"canRemove"`
}

// Service is Quotes.
type Service struct{ q *store.Queries }

// New makes Quotes.
func New(pool *pgxpool.Pool) *Service { return &Service{q: store.New(pool)} }

// mayRemove is the one rule: a person's own quotes, and all for an admin.
func (a Actor) mayRemove(addedBy *int64) bool {
	return a.Admin || (addedBy != nil && *addedBy == a.ID)
}

func (a Actor) sees(r store.Quote) Quote {
	return Quote{ID: r.ID, Text: r.Text, SaidBy: r.SaidBy, CreatedAt: r.CreatedAt, CanRemove: a.mayRemove(r.AddedBy)}
}

func (a Actor) seesAll(rows []store.Quote) []Quote {
	out := make([]Quote, 0, len(rows))
	for _, r := range rows {
		out = append(out, a.sees(r))
	}
	return out
}

// List is a page of the quotes, newest first: those older than the quote
// before (0: from the newest). more says whether there are older ones.
func (s *Service) List(ctx context.Context, a Actor, before int64) (page []Quote, more bool, err error) {
	if before == 0 {
		before = math.MaxInt64
	}
	// One more than a page is read, to know whether another page follows.
	rows, err := s.q.Quotes(ctx, store.QuotesParams{Before: before, Lim: pageSize + 1})
	if err != nil {
		return nil, false, err
	}
	if len(rows) > pageSize {
		rows, more = rows[:pageSize], true
	}
	return a.seesAll(rows), more, nil
}

// Add adds a quote to the list.
func (s *Service) Add(ctx context.Context, a Actor, text, saidBy string) (Quote, error) {
	text, saidBy = strings.TrimSpace(text), strings.TrimSpace(saidBy)
	if text == "" {
		return Quote{}, ErrEmpty
	}
	r, err := s.q.AddQuote(ctx, store.AddQuoteParams{Text: text, SaidBy: saidBy, AddedBy: &a.ID})
	if err != nil {
		return Quote{}, err
	}
	return a.sees(r), nil
}

// Remove takes a quote off the list for everyone.
func (s *Service) Remove(ctx context.Context, a Actor, id int64) error {
	addedBy, err := s.q.QuoteAddedBy(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return fault.NotFound
	}
	if err != nil {
		return err
	}
	if !a.mayRemove(addedBy) {
		return ErrNotYours
	}
	return s.q.DeleteQuote(ctx, id)
}
```

- A refusal is a `fault`: a status, a code the web app can act on, and a
  line for people. Any other error reaches people as "Something went
  wrong" and is logged.
- The list comes in pages. No answer grows without end.

## Joining it to the server

The program makes each service once, in `internal/app/app.go`, and hands
it to the API.

- In `internal/app/app.go`, below `"hearth/internal/push"`, add:

  ```go
  	"hearth/internal/quotes"
  ```

- In `internal/app/app.go`, below `Deck *deck.Service`, add:

  ```go
  	// Quotes is the shared list of quotes (internal/quotes).
  	Quotes *quotes.Service
  ```

- In `internal/app/app.go`, below `a.Deck.RegisterJobs()`, add:

  ```go
  	a.Quotes = quotes.New(a.Pool)
  ```

- In `internal/app/app.go`, after `Notes: a.Notes, Deck: a.Deck,` add `Quotes: a.Quotes,`
- In `internal/httpapi/server.go`, below `"hearth/internal/push"`, add:

  ```go
  	"hearth/internal/quotes"
  ```

- In `internal/httpapi/server.go`, below `deck       *deck.Service`, add:

  ```go
  	quotes     *quotes.Service
  ```

- In `internal/httpapi/server.go`, below `Deck           *deck.Service`, add:

  ```go
  	Quotes         *quotes.Service
  ```

- In `internal/httpapi/server.go`, after `deck: d.Deck,` add `quotes: d.Quotes,`
- In `internal/httpapi/server.go`, below `s.registerDeck()`, add:

  ```go
  	s.registerQuotes()
  ```

## The routes

Create `internal/httpapi/quotes.go`:

```go
package httpapi

// Quotes' routes; internal/quotes holds every rule. All of them are for
// members (Member): guests have no Quotes.

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/quotes"
)

type quotesIn struct {
	Before int64 `query:"before" minimum:"0" doc:"Only quotes older than this one's id; 0 or absent: from the newest"`
}
type quotesOut struct {
	Body struct {
		Quotes []quotes.Quote `json:"quotes"`
		More   bool           `json:"more" doc:"There are older quotes"`
	}
}
type quoteAddIn struct {
	Body struct {
		Text   string `json:"text" minLength:"1" maxLength:"500"`
		SaidBy string `json:"saidBy,omitempty" maxLength:"120"`
	}
}
type quoteOut struct{ Body quotes.Quote }
type quotePath struct {
	Quote int64 `path:"quote"`
}
// registerQuotes registers Quotes' operations.
func (s *Server) registerQuotes() {
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Tags: []string{"Quotes"}}
	}
	actor := func(ctx context.Context) quotes.Actor {
		u := principal(ctx).User
		return quotes.Actor{ID: u.ID, Admin: u.IsAdmin}
	}

	register(s, op("quotes", http.MethodGet, "/quotes", "The list of quotes, newest first"), Member,
		func(ctx context.Context, in *quotesIn) (*quotesOut, error) {
			out := &quotesOut{}
			var err error
			out.Body.Quotes, out.Body.More, err = s.quotes.List(ctx, actor(ctx), in.Before)
			return out, err
		})
	add := op("quote-add", http.MethodPost, "/quotes", "Add a quote")
	add.DefaultStatus = http.StatusCreated
	register(s, add, Member,
		func(ctx context.Context, in *quoteAddIn) (*quoteOut, error) {
			q, err := s.quotes.Add(ctx, actor(ctx), in.Body.Text, in.Body.SaidBy)
			return &quoteOut{Body: q}, err
		})
	register(s, op("quote-remove", http.MethodDelete, "/quotes/{quote}", "Remove a quote you added (an admin: any quote)"), Member,
		func(ctx context.Context, in *quotePath) (*empty, error) {
			return &empty{}, s.quotes.Remove(ctx, actor(ctx), in.Quote)
		})
}
```

`Member` is the access rule: signed in, and not a guest. One check
applies it before any of this code runs, and a route registered without
a rule is refused. The other rules are in `internal/httpapi/access.go`.

The launcher shows the apps the server lists for the person. In `internal/httpapi/auth.go`, above `// The PDF tools, with Signing inside them, need the PDF engine.`, add:

```go
	// Quotes: members, as its routes.
	if u.Kind != users.KindGuest {
		out = append(out, App{ID: "quotes", Name: "Quotes", Path: "/quotes"})
	}
```

Then write the web app's types from the routes:

```sh
(cd web && npm run gen:api)
```

`web/src/api/schema.d.ts` now has your operations. It is generated and
committed too.

## A test of the rules

The tests start a whole Hearth on an empty database and talk to it as
several people. Create `internal/httpapi/quotes_test.go`:

```go
package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
)

// TestQuotes walks Quotes as two people, an admin and a guest: everyone
// with an account reads and adds, a quote is removed by who added it or
// an admin, and a guest has none of it.
func TestQuotes(t *testing.T) {
	e := newEnv(t)
	for _, n := range []string{"ada", "ben"} {
		e.user(n, false, "user")
	}
	e.user("root", true, "user")
	e.user("gus", false, "guest")
	as := map[string]*client{}
	for _, n := range []string{"ada", "ben", "root", "gus"} {
		as[n] = e.client()
		must(t, as[n].signin(n, pw), 200)
	}
	add := func(who, text, saidBy string) int64 {
		t.Helper()
		return num(t, must(t, as[who].do("POST", "/api/v1/quotes", map[string]any{"text": text, "saidBy": saidBy}), 201).body, "id")
	}
	one := func(id int64) string { return fmt.Sprintf("/api/v1/quotes/%d", id) }
	first := add("ada", "  Well begun is half done.  ", "Aristotle")
	second := add("ben", "Less is more.", "")

	// Ben sees both, newest first, and may remove only his own.
	list := must(t, as["ben"].do("GET", "/api/v1/quotes", nil), 200).body["quotes"].([]any)
	if len(list) != 2 {
		t.Fatalf("ben sees %d quotes, want 2", len(list))
	}
	newest, oldest := list[0].(map[string]any), list[1].(map[string]any)
	if newest["text"] != "Less is more." || newest["canRemove"] != true {
		t.Errorf("the newest quote: %v", newest)
	}
	if oldest["text"] != "Well begun is half done." || oldest["canRemove"] != false {
		t.Errorf("ada's quote, as ben sees it: %v", oldest)
	}

	// What is not a quote is refused.
	for _, text := range []string{"", "   ", strings.Repeat("x", 501)} {
		if r := as["ada"].do("POST", "/api/v1/quotes", map[string]any{"text": text}); r.status != 422 {
			t.Errorf("adding %d letters: %d %s", len(text), r.status, r.raw)
		}
	}

	// Removing: not somebody else's, one's own, and any as an admin.
	if r := as["ben"].do("DELETE", one(first), nil); r.status != 403 || r.code() != "not_your_quote" {
		t.Errorf("ben removing ada's quote: %d %s", r.status, r.raw)
	}
	must(t, as["ben"].do("DELETE", one(second), nil), 204)
	must(t, as["root"].do("DELETE", one(first), nil), 204)
	must(t, as["root"].do("DELETE", one(first), nil), 404)

	// A guest is refused everywhere, and has no Quotes in the launcher.
	for _, r := range []resp{
		as["gus"].do("GET", "/api/v1/quotes", nil),
		as["gus"].do("POST", "/api/v1/quotes", map[string]any{"text": "Hello"}),
		as["gus"].do("DELETE", one(first), nil),
	} {
		if r.status != 403 {
			t.Errorf("a guest got %d: %s", r.status, r.raw)
		}
	}
	if hasApp(must(t, as["gus"].do("GET", "/api/v1/auth/me", nil), 200), "quotes") {
		t.Error("a guest has Quotes in the launcher")
	}
	if !hasApp(must(t, as["ada"].do("GET", "/api/v1/auth/me", nil), 200), "quotes") {
		t.Error("ada has no Quotes in the launcher")
	}
}

// TestQuotesPages reads a list longer than a page to its end.
func TestQuotesPages(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "user")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	for i := range 51 {
		must(t, c.do("POST", "/api/v1/quotes", map[string]any{"text": fmt.Sprintf("Quote %d", i)}), 201)
	}
	r := must(t, c.do("GET", "/api/v1/quotes", nil), 200)
	page := r.body["quotes"].([]any)
	if len(page) != 50 || r.body["more"] != true {
		t.Fatalf("the first page: %d quotes, more %v", len(page), r.body["more"])
	}
	last := num(t, page[49].(map[string]any), "id")
	r = must(t, c.do("GET", fmt.Sprintf("/api/v1/quotes?before=%d", last), nil), 200)
	if page = r.body["quotes"].([]any); len(page) != 1 || r.body["more"] != false {
		t.Fatalf("the second page: %d quotes, more %v", len(page), r.body["more"])
	}
}
```

```sh
go test ./internal/httpapi -run 'TestQuotes|TestApps|TestEveryRouteDocumented|TestAPIContract'
go test ./internal/db -run 'TestForeignKeysHaveIndexes'
```

The test that matters most is the one of what is refused: somebody
else's quote, a guest, an empty quote. A proposal without it is sent
back.

## The registration

One file tells the web app everything about an app. Create `web/src/modules/quotes.ts`:

```ts
// Quotes (internal/quotes): one list of quotes everyone here adds to. In
// the launcher's Organise group; its screen's code loads when it opens.
import { type HearthModule, lazyScreen } from '../shell/modules'

export const quotes: HearthModule = {
  id: 'quotes', name: 'Quotes', icon: 'quote', route: '/quotes', order: 68, kind: 'app', group: 'organise',
  screen: lazyScreen(() => import('../screens/quotes/Quotes')),
}
```

[Adding a module](modules.md) lists what else can stand there. Then name
it in three places:

- In `web/src/modules/index.ts`, below `import { deck } from './deck'`, add:

  ```ts
  import { quotes } from './quotes'
  ```

- In `web/src/modules/index.ts`, after `notes, deck,` add `quotes,`
- In `web/src/modules/links.cases.json`, above `"tables": [`, add:

  ```json
    "quotes": [
      {"path": "/quotes", "says": null}
    ],
  ```

The last one lists the app's addresses and what someone reads there who
may not open it; `null` means the address holds nothing private.

The launcher is on the first page, which carries only the icons it
draws. The quotation mark was among the others, so it moves:

- In `web/scripts/icons.mjs`, delete the line `quote: 'mdiFormatQuoteClose',`
- In `web/src/ui/icons.tsx`, after `mdiTable, mdiClipboardTextOutline,` add `mdiFormatQuoteClose,`
- In `web/src/ui/icons.tsx`, below `forms: mdiClipboardTextOutline,`, add:

  ```ts
    // Quotes, in the launcher; also a quote in the editors.
    quote: mdiFormatQuoteClose,
  ```

```sh
(cd web && npm run icons)
```

## The screen

Create `web/src/screens/quotes/Quotes.tsx`:

```tsx
// Quotes' one screen (/quotes): the list, newest first, adding a quote,
// and removing one's own. Who may remove what is the server's to say
// (canRemove); the screen only shows the button.
import { useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { AppFrame } from '../../ui/layout'
import { ask, Button, Dialog, Empty, ErrorText, Field, IconButton, Loading, Page, useAction } from '../../ui/ui'

type Quote = Schemas['Quote']
const read = (before = 0) => api<Schemas['QuotesOutBody']>('GET', `/quotes?before=${before}`)

export default function Quotes() {
  const { data, error, reload, setData } = useData(() => read())
  const [adding, setAdding] = useState(false)
  useUsable(data !== null)

  const older = useAction(async () => {
    const next = await read(data!.quotes.at(-1)!.id)
    setData({ quotes: [...data!.quotes, ...next.quotes], more: next.more })
  })
  const remove = useAction(async (q: Quote) => {
    if (!(await ask('Remove this quote for everyone?', 'Remove'))) return
    await api('DELETE', `/quotes/${q.id}`)
    setData({ ...data!, quotes: data!.quotes.filter((x) => x.id !== q.id) })
  })

  return (
    <AppFrame>
      <Page title="Quotes" action={<Button kind="primary" icon="plus" onClick={() => setAdding(true)}>Add quote</Button>}>
        <ErrorText error={error ?? older.error ?? remove.error} />
        {data === null ? !error && <Loading /> : data.quotes.length === 0 ? <Empty icon="quote" text="No quotes" /> : (
          <ul className="list" aria-label="Quotes">
            {data.quotes.map((q) => (
              <li key={q.id}>
                <span className="list-main">
                  <span className="list-text">
                    <span>{q.text}</span>
                    {q.saidBy && <span className="muted">{q.saidBy}</span>}
                  </span>
                </span>
                {q.canRemove && <IconButton icon="trash" label="Remove quote" onClick={() => void remove.run(q)} />}
              </li>
            ))}
          </ul>
        )}
        {data?.more && <div className="actions"><Button busy={older.busy} onClick={() => void older.run()}>Show older</Button></div>}
      </Page>
      <AddQuote open={adding} onClose={() => setAdding(false)} onAdded={() => void reload()} />
    </AppFrame>
  )
}

function AddQuote({ open, onClose, onAdded }: { open: boolean; onClose: () => void; onAdded: () => void }) {
  const [text, setText] = useState('')
  const [saidBy, setSaidBy] = useState('')
  const save = useAction(async () => {
    await api('POST', '/quotes', { text, saidBy })
    setText('')
    setSaidBy('')
    onAdded()
    onClose()
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    void save.run()
  }
  return (
    <Dialog open={open} title="Add quote" onClose={onClose}>
      <form className="stack" onSubmit={submit}>
        <Field label="Quote" required maxLength={500} value={text} onChange={(e) => setText(e.target.value)} autoFocus />
        <Field label="Who said it" maxLength={120} value={saidBy} onChange={(e) => setSaidBy(e.target.value)} />
        <ErrorText error={save.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={save.busy}>Add</Button></div>
      </form>
    </Dialog>
  )
}
```

There is no stylesheet: the frame, the page, the list, the dialog and its
fields are Hearth's own parts (`web/src/ui`), and they bring the phone's
layout, the dark theme and the keyboard with them. An administrator sees
every part at `/admin/design` of a running Hearth. When an app does need a style of its
own, it takes its colours and sizes from the tokens in
`web/src/styles.css`.

Labels say what a control does. Screens have no sentences explaining how
to use them; that is the manual's work.

## Looking at it

```sh
(cd web && npm run build)
go run ./cmd/hearth
```

Open http://localhost:8080, sign in and choose Quotes under All apps in
the launcher. The web app is packed into the program, so after a change
to it, stop the server and run both lines again.

## A test in the browser

Create `web/e2e/quotes.spec.ts`:

```ts
// Quotes: adding one, seeing somebody else's without a way to remove it,
// and removing one's own.
// Screenshots quotes-* (light and dark).
import { expect, test } from '@playwright/test'
import { api, expectInside, makeUser, openApp, password, shotThemes, signIn, signedIn, unique } from './helpers'

test('quotes are added, read by everyone and removed by who added them', async ({ page, baseURL }, info) => {
  const ada = unique(info, 'ada')
  const ben = unique(info, 'ben')
  await makeUser(baseURL!, ada)
  await makeUser(baseURL!, ben)
  // The list is one for the whole server, so this run's quotes carry
  // names of their own.
  const bens = `Less is more, says ${ben}.`
  const adas = `Well begun is half done, says ${ada}.`
  const b = await api(baseURL!, ben, password)
  await b.call('POST', '/quotes', { text: bens })
  await b.dispose()

  await signIn(page, ada, password)
  await signedIn(page)
  await openApp(page, 'Quotes')
  await page.getByRole('button', { name: 'Add quote' }).click()
  const dialog = page.getByRole('dialog', { name: 'Add quote' })
  await dialog.getByLabel('Quote').fill(adas)
  await dialog.getByLabel('Who said it').fill('Aristotle')
  await expectInside(dialog)
  await shotThemes(page, info, 'quotes-add')
  await dialog.getByRole('button', { name: 'Add', exact: true }).click()
  await expect(dialog).toBeHidden()

  const list = page.getByRole('list', { name: 'Quotes' })
  const mine = list.getByRole('listitem').filter({ hasText: adas })
  const theirs = list.getByRole('listitem').filter({ hasText: bens })
  await expect(mine).toContainText('Aristotle')
  await expect(theirs).toBeVisible()
  await expect(theirs.getByRole('button', { name: 'Remove quote' })).toHaveCount(0)
  await shotThemes(page, info, 'quotes')

  await mine.getByRole('button', { name: 'Remove quote' }).click()
  await page.getByRole('dialog', { name: 'Remove' }).getByRole('button', { name: 'Remove', exact: true }).click()
  await expect(mine).toHaveCount(0)
  await expect(theirs).toBeVisible()
})
```

The tests start a server of their own. The first line fetches the
browsers and is needed once. `desktop` and `phone` are Chromium;
`iphone-webkit` is Safari's engine at an iPhone's size, and is there when
`E2E_WEBKIT=1` asks for it:

```sh
(cd web && npx playwright install --with-deps chromium webkit)
(cd web && E2E_WEBKIT=1 npx playwright test quotes --project=desktop --project=phone --project=iphone-webkit)
```

The pictures are in `web/screenshots`, light and dark. Look at every one
of them. They also go into your proposal.

Two tests walk every screen of Hearth, and a new one joins them. The
first checks colours and surfaces, the second the rules for phones:

- In `web/e2e/surfaces.spec.ts`, below `screen('deck', '/deck'),`, add:

  ```ts
    screen('quotes', '/quotes'),
  ```

- At the end of `web/e2e/mobile.spec.ts`, add:

  ```ts

  test('quotes', async ({ page, baseURL }, info) => {
    const w = new Walk(page, info)
    const who = unique(info, 'mobquotes')
    await makeUser(baseURL!, who)
    const a = await api(baseURL!, who, password)
    await a.call('POST', '/quotes', { text: 'The best time to plant a tree was twenty years ago. The second best time is now.', saidBy: 'A proverb' })
    await a.dispose()
    await signIn(page, who, password)
    await signedIn(page)
    await w.part('quotes', async () => {
      await page.goto('/quotes')
      await expect(page.getByText('The best time to plant a tree').first()).toBeVisible()
      await w.step('quotes')
    })
    await w.dialog('quotes-add', async () => {
      await page.getByRole('button', { name: 'Add quote' }).click()
    })
    w.done()
  })
  ```

```sh
(cd web && npx playwright test surfaces --project=desktop --project=phone)
(cd web && npx playwright test mobile --project=iphone-15 -g quotes)
```

## The manual page

Create `docs/manual/user/quotes.md`:

````md
# Quotes

Quotes is one list of quotes for everyone with an account on your
Hearth. Guests do not have it.

![The list of quotes.](../images/quotes.png)

## Adding a quote

Select Add quote, type the quote and who said it, and select Add.

## Removing a quote

Select Remove quote next to a quote you added. It is removed for
everyone. Administrators can remove any quote.
````

- In `docs/manual/user/pages.txt`, below `deck`, add:

  ```text
  quotes
  ```

The picture is taken by a test, from sample data. At the end of `web/e2e/docs-shots.spec.ts`, add:

```ts

test('quotes', async ({ page, baseURL }) => {
  await asAlex(page, baseURL!)
  await shot(page, 'quotes', async () => {
    const a = await api(baseURL!, 'alex', password)
    await a.call('POST', '/quotes', { text: 'Well begun is half done.', saidBy: 'Aristotle' })
    await a.call('POST', '/quotes', { text: 'Many hands make light work.', saidBy: 'A proverb' })
    await a.dispose()
    await page.goto('/quotes')
    await expect(page.getByText('Well begun is half done.')).toBeVisible()
  })
})
```

```sh
(cd web && DESIGN_SHOTS=docs npx playwright test docs-shots --project=desktop -g quotes)
cp web/screenshots/docs/quotes.png docs/manual/images/
```

## One thing more: search

An app works without this step. With it, the search at the top of every
page finds quotes too. It touches each layer once, so it is also a short
repetition of the whole page.

- At the end of `internal/db/queries/quotes.sql`, add:

  ```sql

  -- name: SearchQuotes :many
  SELECT * FROM quotes
  WHERE position(lower(sqlc.arg(term)::text) IN lower(text || ' ' || said_by)) > 0
  ORDER BY id DESC LIMIT sqlc.arg(lim)::int;
  ```

- At the end of `internal/quotes/quotes.go`, add:

  ```go

  // Search finds the newest quotes holding the words as typed, in the
  // quote or in who said it.
  func (s *Service) Search(ctx context.Context, a Actor, term string, limit int32) ([]Quote, error) {
  	term = strings.TrimSpace(term)
  	if term == "" {
  		return []Quote{}, nil
  	}
  	rows, err := s.q.SearchQuotes(ctx, store.SearchQuotesParams{Term: term, Lim: min(limit, pageSize)})
  	if err != nil {
  		return nil, err
  	}
  	return a.seesAll(rows), nil
  }
  ```

- In `internal/httpapi/quotes.go`, above `// registerQuotes registers Quotes' operations.`, add:

  ```go

  type quotesSearchIn struct {
  	Q     string `query:"q" maxLength:"200"`
  	Limit int32  `query:"limit" minimum:"1" maximum:"50" default:"20"`
  }
  type quotesFoundOut struct {
  	Body struct {
  		Quotes []quotes.Quote `json:"quotes"`
  	}
  }
  ```

- In `internal/httpapi/quotes.go`, above `add := op("quote-add", http.MethodPost, "/quotes", "Add a quote")`, add:

  ```go
  	register(s, op("quotes-search", http.MethodGet, "/quotes/search", "Find quotes by their words"), Member,
  		func(ctx context.Context, in *quotesSearchIn) (*quotesFoundOut, error) {
  			out := &quotesFoundOut{}
  			var err error
  			out.Body.Quotes, err = s.quotes.Search(ctx, actor(ctx), in.Q, in.Limit)
  			return out, err
  		})
  ```

- In `internal/httpapi/quotes_test.go`, above `// A guest is refused everywhere, and has no Quotes in the launcher.`, add:

  ```go
  	// Search finds a word in the quote or in who said it.
  	add("ada", "The garden is the best teacher.", "Gertrude")
  	for _, q := range []string{"GARDEN", "gertrude"} {
  		if found := must(t, as["ben"].do("GET", "/api/v1/quotes/search?q="+q, nil), 200).body["quotes"].([]any); len(found) != 1 {
  			t.Errorf("searching %q found %d quotes, want 1", q, len(found))
  		}
  	}
  ```

- In `web/src/modules/quotes.ts`, after `type HearthModule,` add `lazyRemote,`
- In `web/src/modules/quotes.ts`, below `screen: lazyScreen(() => import('../screens/quotes/Quotes')),`, add:

  ```ts
    search: [{ id: 'quotes', name: 'Quotes', order: 36, remote: lazyRemote(() => import('../screens/quotes/search'), 'searchQuotes') }],
  ```

- Create `web/src/screens/quotes/search.ts`:

  ```ts
  // Quotes in the header's search. Loaded with the first search, never
  // with the first page.
  import { api, type Schemas } from '../../api/client'
  import type { PageAsk, SearchPage } from '../../shell/modules'

  export async function searchQuotes(term: string, ask: PageAsk): Promise<SearchPage> {
    const r = await api<Schemas['QuotesFoundOutBody']>('GET', `/quotes/search?q=${encodeURIComponent(term)}&limit=${ask.limit}`)
    return { items: r.quotes.map((q) => ({ href: '/quotes', title: q.text, sub: q.saidBy, icon: 'quote' })) }
  }
  ```

- In `web/e2e/quotes.spec.ts`, above `await mine.getByRole('button', { name: 'Remove quote' }).click()`, add:

  ```ts
    await page.goto(`/search?q=${encodeURIComponent(ben)}`)
    await page.getByRole('link', { name: bens }).click()
    await expect(page).toHaveURL(/\/quotes$/)
  ```

- At the end of `docs/manual/user/quotes.md`, add:

  ````md

  ## Finding a quote

  Type a word of the quote, or the name of who said it, in the search at
  the top of the page.
  ````

```sh
sqlc generate
(cd web && npm run gen:api && npm run build)
go test ./internal/httpapi -run 'TestQuotes|TestEveryRouteDocumented|TestAPIContract'
(cd web && E2E_WEBKIT=1 npx playwright test quotes --project=desktop --project=phone --project=iphone-webkit)
```

Home can show something of an app as well: `sections` in
[Adding a module](modules.md).

## Before you propose it

```sh
gofmt -w internal/quotes internal/httpapi/quotes.go internal/httpapi/quotes_test.go internal/httpapi/server.go internal/app/app.go
go vet ./internal/quotes ./internal/httpapi ./internal/app
(cd web && npm run lint && npm test && npm run size -- --check)
git add -A
git commit -m "Quotes: one list of quotes for everyone"
```

If the size check names a part you did not touch, some limits are nearly
full: say so in the proposal and leave the numbers as they are.

## How long it takes

Measured on a test machine with six processor cores for the job, with
the downloads and Docker images already there. The first run on your
computer takes longer.

| Command | Time |
| --- | --- |
| The three parts built in Docker, once | 1 to 3.5 minutes |
| `npm ci` and `npm run build` | 1 minute |
| `scripts/test.sh --keep` | 7 seconds |
| `go run ./cmd/hearth`, until it answers | 15 to 30 seconds |
| `sqlc generate` | 2 seconds |
| `npm run gen:api` | 10 to 40 seconds |
| The Go tests of the app | 30 to 40 seconds |
| `npm run build` | 40 to 60 seconds |
| The browser test, three sizes | 40 seconds |
| `surfaces`, computer and phone | 3.5 minutes |
| The phone check of the app | 30 seconds |
| The manual's picture | 45 seconds |

CONTRIBUTING.md, at the top of the repository, says how to propose it.
