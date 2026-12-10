//go:build loadtest

package httpapi_test

// TestManyPeople is the many-people load test (docs/performance.md, "Many
// people at once"): one whole Hearth on the test services, filled with
// made-up people, files, shares, chats, Talk rooms and mail, then used by
// 50, 200 and 500 people at once, each doing what people do (folders,
// big folders, opening files, search by words and by meaning, Copilot,
// Talk, mail) with a short pause between actions and the event stream
// open. It prints each action's p50, p95 and p99, the errors, and what
// Hearth, Postgres, Qdrant and Valkey used, phase by phase.
//
// Not part of the suite: the build tag loadtest keeps it out of every
// ordinary run. A test machine only, never this server (it fills about
// 120,000 files and keeps every core busy for half an hour):
//
//	RUNNER_NO_RACE=1 the test runner go-test WORKTREE ./internal/httpapi -tags loadtest \
//	  -run TestManyPeople -v -timeout 120m [-load.levels 50,200,500 ...]
//
// Each phase also prints one line "LOADRESULT {json}" for the chart.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"runtime/pprof"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/copilot"
	"hearth/internal/files"
	"hearth/internal/llm/llmtest"
	"hearth/internal/talk/talktest"
	"hearth/internal/users"
)

var (
	loadLevels   = flag.String("load.levels", "50,200,500", "people at once, one phase each")
	loadSecs     = flag.Int("load.secs", 60, "measured seconds of each phase (after 10 s of warm-up)")
	loadAccounts = flag.Int("load.accounts", 500, "accounts made (at least the largest level)")
	loadDocs     = flag.Int("load.docs", 40, "text files per person (indexed)")
	loadBig      = flag.Int("load.big", 40, "folders of 2,000 files, each shared with a share of the people")
	loadHuge     = flag.Int("load.huge", 2, "folders of 8,000 files, shared with half the people each")
	loadThink    = flag.Duration("load.think", time.Second, "a person's mean pause between actions")
	loadConns    = flag.Int("load.dbconns", 40, "Hearth's database pool (live's DATABASE_MAX_CONNS)")
	loadExtra    = flag.String("load.extra", "nosearch,flatout", "extra phases at the largest level: nosearch (the same mix without search), flatout (100 people, no pauses); nocache: every phase first with the accounts cache off")
	loadNoMail   = flag.Bool("load.nomail", false, "leave mail out")
	loadMailMsgs = flag.Int("load.mailmsgs", 50, "messages in each of the three test mailboxes (every person's account is indexed on its own)")
)

// lp is one made-up person: an account, a signed-in browser, and what
// they have.
type lp struct {
	id    int64
	name  string
	hc    *http.Client
	csrf  string
	docs  []string // their own text files
	dirs  []string // their own folders
	big   string   // a shared folder of 2,000, as placed in their files
	huge  string   // a shared folder of 8,000 ("" if none)
	room  int64    // their Talk room
	mail  int      // their mail account (0: none)
	jacct string
	inbox string
}

// lresult is one request's outcome.
type lresult struct {
	status int
	err    error
}

func (p *lp) req(base, method, path string, body any) (lresult, []byte) {
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	default:
		raw, _ := json.Marshal(b)
		rd = bytes.NewReader(raw)
	}
	r, _ := http.NewRequest(method, base+path, rd)
	if rd != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		r.Header.Set("Origin", base)
	}
	if p.csrf != "" {
		r.Header.Set("X-CSRF-Token", p.csrf)
	}
	res, err := p.hc.Do(r)
	if err != nil {
		return lresult{err: err}, nil
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	return lresult{status: res.StatusCode, err: err}, raw
}

func (r lresult) ok() bool { return r.err == nil && r.status >= 200 && r.status < 300 }

// vocabulary is the made-up language the files are written in: syllables
// joined, so the English stemmer keeps them whole.
func loadVocabulary(n int) []string {
	syl := []string{"ka", "lo", "mi", "ra", "ten", "vu", "sor", "pel", "dax", "ni", "qua", "bel", "tor", "fin", "gu", "ze"}
	seen := map[string]bool{}
	r := mrand.New(mrand.NewPCG(7, 7))
	var out []string
	for len(out) < n {
		w := ""
		for range 2 + r.IntN(2) {
			w += syl[r.IntN(len(syl))]
		}
		if !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	return out
}

// zipf picks words as a language does: a few often, most rarely.
type zipfWords struct {
	words []string
	z     *mrand.Zipf
}

func newZipf(words []string, seed uint64) *zipfWords {
	r := mrand.New(mrand.NewPCG(seed, seed+1))
	return &zipfWords{words: words, z: mrand.NewZipf(r, 1.1, 2, uint64(len(words)-1))}
}

func (z *zipfWords) next() string { return z.words[z.z.Uint64()] }

// document writes a few sections of made-up prose (several index parts).
func loadDocument(z *zipfWords, r *mrand.Rand) []byte {
	var b strings.Builder
	for s := range 2 + r.IntN(4) {
		fmt.Fprintf(&b, "# Section %d %s\n\n", s+1, z.next())
		for range 2 + r.IntN(4) {
			for i := range 40 + r.IntN(60) {
				if i > 0 {
					b.WriteByte(' ')
				}
				b.WriteString(z.next())
			}
			b.WriteString(".\n\n")
		}
	}
	return []byte(b.String())
}

// parallel runs f(i) for i in [0, n) on k goroutines; the first error
// stops the test.
func parallel(t *testing.T, n, k int, f func(i int) error) {
	t.Helper()
	var next atomic.Int64
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	for range k {
		wg.Go(func() {
			for {
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}
				if err := f(i); err != nil {
					mu.Lock()
					if first == nil {
						first = fmt.Errorf("item %d: %w", i, err)
					}
					mu.Unlock()
					return
				}
			}
		})
	}
	wg.Wait()
	if first != nil {
		t.Fatal(first)
	}
}

func TestManyPeople(t *testing.T) {
	ctx := context.Background()
	var levels []int
	for _, s := range strings.Split(*loadLevels, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil {
			t.Fatal(err)
		}
		levels = append(levels, n)
	}
	top := slices.Max(levels)
	accounts := max(*loadAccounts, top)
	t.Logf("race detector on: %v (figures count only without it); GOMAXPROCS %d", raceOn, runtime.GOMAXPROCS(0))

	// ---- Hearth -------------------------------------------------------
	stand := llmtest.New()
	ls := httptest.NewServer(stand)
	t.Cleanup(ls.Close)
	qurl, qkey := os.Getenv("TEST_QDRANT_URL"), os.Getenv("TEST_QDRANT_KEY")
	if qurl == "" {
		t.Skip("TEST_QDRANT_URL not set; run through scripts/test.sh")
	}
	e := newEnv(t, func(c *config.Config) {
		c.DatabaseMaxConns = int32(*loadConns)
		c.LiteLLM = config.LiteLLM{URL: ls.URL, Key: llmtest.Key}
		c.Qdrant = config.Qdrant{URL: qurl, Key: qkey}
		c.Jobs = config.Jobs{PauseMemory: 100, PauseCPU: 100, TimeZone: time.UTC}
		c.Talk = config.Talk{Enabled: true, SealedCopyDefault: true}
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}}
		c.Signin.PerNetwork = 1 << 30
		c.Signin.HashesAtOnce = runtime.GOMAXPROCS(0)
	})
	rctx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	set, err := e.app.Content.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	set.RateDay, set.RateNight = 100000, 100000
	set.EmbedModel = "standin-embed"
	if _, err := e.app.Content.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Copilot.SetAdmin(ctx, copilot.CopilotAdmin{Enabled: true, Model: "standin"}); err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.app.Jobs.Run(rctx) }()
	go e.app.Mail.Run(rctx)

	// ---- people -------------------------------------------------------
	began := time.Now()
	people := make([]*lp, accounts)
	parallel(t, accounts, runtime.GOMAXPROCS(0), func(i int) error {
		name := fmt.Sprintf("p%04d", i)
		u, err := e.app.Users.Create(ctx, audit.Actor{Name: "load"}, users.NewUser{Username: name, Password: pw, Kind: "user"})
		if err != nil {
			return err
		}
		jar, _ := cookiejar.New(nil)
		p := &lp{id: u.ID, name: name, hc: &http.Client{Jar: jar, Timeout: 2 * time.Minute,
			Transport: &http.Transport{MaxIdleConnsPerHost: 4, IdleConnTimeout: 5 * time.Minute}}}
		r, raw := p.req(e.base, "POST", "/api/v1/auth/signin", map[string]string{"login": name, "password": pw})
		if !r.ok() {
			return fmt.Errorf("signin %s: %d %v %s", name, r.status, r.err, raw)
		}
		var body struct {
			CSRF string `json:"csrf"`
		}
		_ = json.Unmarshal(raw, &body)
		p.csrf = body.CSRF
		people[i] = p
		return nil
	})
	t.Logf("setup: %d accounts made and signed in in %s", accounts, time.Since(began).Round(time.Second))

	// Their files: a few folders of text (the indexed part), and the big
	// folders (names only: the indexer reads nothing in them).
	began = time.Now()
	vocab := loadVocabulary(4000)
	dirs := []string{"/Docs", "/Docs/Team", "/Docs/Notes", "/Projects", "/Projects/Plans"}
	parallel(t, accounts, runtime.GOMAXPROCS(0)*2, func(i int) error {
		p := people[i]
		u := files.User{ID: p.id, Username: p.name}
		for _, d := range dirs {
			if _, err := e.app.Files.Mkdir(ctx, u, d); err != nil {
				return err
			}
		}
		p.dirs = append([]string{"/"}, dirs...)
		z := newZipf(vocab, uint64(i)+1)
		r := mrand.New(mrand.NewPCG(uint64(i), 99))
		for n := range *loadDocs {
			path := fmt.Sprintf("%s/doc-%03d.md", dirs[n%len(dirs)], n)
			body := loadDocument(z, r)
			if _, _, err := e.app.Files.Write(ctx, u, path, bytes.NewReader(body), int64(len(body)), files.WriteOptions{}); err != nil {
				return err
			}
			p.docs = append(p.docs, path)
		}
		return nil
	})
	t.Logf("setup: %d text files in %s", accounts**loadDocs, time.Since(began).Round(time.Second))
	began = time.Now()
	type bigFolder struct {
		owner      int
		path       string
		n          int
		recipients []int
	}
	var folders []bigFolder
	for k := range *loadBig {
		f := bigFolder{owner: k % accounts, path: fmt.Sprintf("/Archive %02d", k), n: 2000}
		for j := k; j < accounts; j += *loadBig {
			if j != f.owner {
				f.recipients = append(f.recipients, j)
			}
		}
		folders = append(folders, f)
	}
	for k := range *loadHuge {
		f := bigFolder{owner: (*loadBig + k) % accounts, path: fmt.Sprintf("/Scans %d", k), n: 8000}
		for j := k; j < accounts; j += *loadHuge {
			if j != f.owner {
				f.recipients = append(f.recipients, j)
			}
		}
		folders = append(folders, f)
	}
	small := make([]byte, 96)
	_, _ = rand.Read(small)
	for _, f := range folders {
		p := people[f.owner]
		u := files.User{ID: p.id, Username: p.name}
		if _, err := e.app.Files.Mkdir(ctx, u, f.path); err != nil {
			t.Fatal(err)
		}
		// Kept out of the index (Settings, Copilot), as a folder of scans
		// would be: a hundred thousand names-only documents would keep
		// the indexer busy for an hour before the first phase.
		if r, raw := p.req(e.base, "POST", "/api/v1/me/index/excluded", map[string]string{"path": f.path}); !r.ok() {
			t.Fatalf("exclude: %d %v %s", r.status, r.err, raw)
		}
		parallel(t, f.n, runtime.GOMAXPROCS(0)*2, func(i int) error {
			_, _, err := e.app.Files.Write(ctx, u, fmt.Sprintf("%s/scan-%05d.dat", f.path, i), bytes.NewReader(small), int64(len(small)), files.WriteOptions{})
			return err
		})
	}
	t.Logf("setup: %d big folders written in %s", len(folders), time.Since(began).Round(time.Second))

	// Shares: each person's Team folder with the next three people, and
	// each big folder with its recipients. The share is placed in the
	// recipient's files at once, as Add to My files does.
	began = time.Now()
	share := func(owner *lp, path string, with *lp) (string, error) {
		r, raw := owner.req(e.base, "POST", "/api/v1/shares", map[string]any{"path": path, "type": "user", "withId": with.id, "permissions": 1})
		if r.status != 201 {
			return "", fmt.Errorf("share %s of %s: %d %v %s", path, owner.name, r.status, r.err, raw)
		}
		var b struct {
			ID int64 `json:"id"`
		}
		_ = json.Unmarshal(raw, &b)
		n, err := e.app.Files.PlaceShare(ctx, files.User{ID: with.id, Username: with.name}, b.ID)
		return n.Path, err
	}
	nshares := 0
	parallel(t, accounts, runtime.GOMAXPROCS(0)*2, func(i int) error {
		for k := 1; k <= 3 && accounts > 3; k++ {
			if _, err := share(people[i], "/Docs/Team", people[(i+k)%accounts]); err != nil {
				return err
			}
		}
		return nil
	})
	nshares += accounts * 3
	for _, f := range folders {
		owner := people[f.owner]
		parallel(t, len(f.recipients), runtime.GOMAXPROCS(0)*2, func(i int) error {
			with := people[f.recipients[i]]
			at, err := share(owner, f.path, with)
			if err != nil {
				return err
			}
			if f.n > 2000 {
				with.huge = at
			} else {
				with.big = at
			}
			return nil
		})
		nshares += len(f.recipients)
	}
	for _, f := range folders {
		p := people[f.owner]
		if f.n > 2000 {
			p.huge = f.path
		} else if p.big == "" {
			p.big = f.path
		}
	}
	t.Logf("setup: %d shares in %s", nshares, time.Since(began).Round(time.Second))

	// Talk: keys for everyone, Standard group rooms of ten with a hundred
	// messages each.
	began = time.Now()
	parallel(t, accounts, runtime.GOMAXPROCS(0)*2, func(i int) error {
		p := people[i]
		unlock := make([]byte, 32)
		_, _ = rand.Read(unlock)
		r, raw := p.req(e.base, "POST", "/api/v1/talk/keys", map[string]any{"public": talktest.NewPerson(p.id).Public, "sealed": talktest.SealedIdentity(1), "unlock": unlock})
		if !r.ok() {
			return fmt.Errorf("talk keys: %d %v %s", r.status, r.err, raw)
		}
		return nil
	})
	rooms := (accounts + 9) / 10
	parallel(t, rooms, runtime.GOMAXPROCS(0), func(k int) error {
		owner := people[k*10]
		members := []int64{}
		for j := k*10 + 1; j < min(accounts, k*10+10); j++ {
			members = append(members, people[j].id)
		}
		r, raw := owner.req(e.base, "POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": fmt.Sprintf("Team %d", k), "members": members, "standard": true})
		if !r.ok() {
			return fmt.Errorf("room: %d %v %s", r.status, r.err, raw)
		}
		var b struct {
			ID int64 `json:"id"`
		}
		_ = json.Unmarshal(raw, &b)
		for j := k * 10; j < min(accounts, k*10+10); j++ {
			people[j].room = b.ID
		}
		z := newZipf(vocab, uint64(k)+5000)
		for m := range 100 {
			from := people[k*10+m%min(10, accounts-k*10)]
			text := z.next() + " " + z.next() + " " + z.next() + " " + z.next()
			r, raw := from.req(e.base, "POST", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", b.ID),
				map[string]any{"body": plainBody(b.ID, from.id, 1, 0, `{"v":1,"text":`+jsonString(text)+`}`)})
			if !r.ok() {
				return fmt.Errorf("talk message: %d %v %s", r.status, r.err, raw)
			}
		}
		return nil
	})
	t.Logf("setup: %d Talk rooms, %d messages in %s", rooms, rooms*100, time.Since(began).Round(time.Second))

	// Copilot: three chats each, through the stand-in model.
	began = time.Now()
	parallel(t, accounts, runtime.GOMAXPROCS(0)*2, func(i int) error {
		p := people[i]
		z0 := newZipf(vocab, uint64(i)+4242)
		for range 3 {
			r, raw := p.req(e.base, "POST", "/api/v1/copilot/send", map[string]any{"chat": 0, "text": "What do my notes say about " + z0.next() + "?"})
			if !r.ok() {
				return fmt.Errorf("copilot: %d %v %.300s", r.status, r.err, raw)
			}
		}
		return nil
	})
	t.Logf("setup: %d Copilot chats in %s", accounts*3, time.Since(began).Round(time.Second))

	// Mail: everyone connects one of the test server's mailboxes (each
	// mailbox shared by a third of the people), each with -load.mailmsgs
	// messages.
	mailOn := false
	if base, list := os.Getenv("MAIL_TEST_JMAP_URL"), strings.Fields(os.Getenv("MAIL_TEST_USERS")); base != "" && len(list) >= 3 && !*loadNoMail {
		began = time.Now()
		mailOn = true
		parallel(t, accounts, runtime.GOMAXPROCS(0)*2, func(i int) error {
			p := people[i]
			l, pass, _ := strings.Cut(list[i%3], ":")
			r, raw := p.req(e.base, "POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": l, "secret": pass, "auth": "password"})
			if r.status != 201 {
				return fmt.Errorf("mail account: %d %v %s", r.status, r.err, raw)
			}
			var b struct {
				Account struct {
					ID int `json:"id"`
				} `json:"account"`
			}
			_ = json.Unmarshal(raw, &b)
			p.mail = b.Account.ID
			r, raw = p.req(e.base, "GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", p.mail), nil)
			if !r.ok() {
				return fmt.Errorf("mail session: %d %s", r.status, raw)
			}
			var s struct {
				Primary map[string]string `json:"primaryAccounts"`
			}
			_ = json.Unmarshal(raw, &s)
			p.jacct = s.Primary["urn:ietf:params:jmap:mail"]
			res, err := loadJMAP(p, e.base, []any{"Mailbox/get", map[string]any{"accountId": p.jacct}, "m"})
			if err != nil {
				return err
			}
			for _, m := range res["m"]["list"].([]any) {
				mb := m.(map[string]any)
				if mb["role"] == "inbox" {
					p.inbox = mb["id"].(string)
				}
			}
			if p.inbox == "" {
				return fmt.Errorf("no inbox for %s", l)
			}
			return nil
		})
		run := fmt.Sprintf("load%d", time.Now().UnixNano()%1e9)
		for k := range 3 {
			p := people[k]
			z := newZipf(vocab, uint64(k)+777)
			for batch := range (*loadMailMsgs + 49) / 50 {
				create := map[string]any{}
				for n := range min(50, *loadMailMsgs-batch*50) {
					create[fmt.Sprintf("m%d", n)] = map[string]any{
						"mailboxIds": map[string]bool{p.inbox: true}, "keywords": map[string]bool{},
						"from": []map[string]string{{"email": "sender" + strconv.Itoa(n) + "@example.org"}}, "to": []map[string]string{{"email": "me@example.org"}},
						"subject":    fmt.Sprintf("%s %s %s %d-%d", run, z.next(), z.next(), batch, n),
						"bodyValues": map[string]any{"t": map[string]string{"value": strings.Repeat(z.next()+" ", 80)}}, "textBody": []map[string]string{{"partId": "t", "type": "text/plain"}}}
				}
				if _, err := loadJMAP(p, e.base, []any{"Email/set", map[string]any{"accountId": p.jacct, "create": create}, "e"}); err != nil {
					t.Fatal(err)
				}
			}
		}
		t.Logf("setup: %d mail accounts on 3 mailboxes, %d messages each, in %s", accounts, *loadMailMsgs, time.Since(began).Round(time.Second))
	} else {
		t.Log("setup: no mail (no test mail server, or -load.nomail)")
	}

	// ---- the index settles ---------------------------------------------
	began = time.Now()
	time.Sleep(3 * time.Second)
	for last := time.Now(); ; {
		var n int
		if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind LIKE 'index.%'
			AND state IN ('pending', 'running') AND run_at < now() + interval '30 seconds'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		if time.Since(last) > 30*time.Second {
			t.Logf("setup: index jobs waiting: %d (%s)", n, time.Since(began).Round(time.Second))
			last = time.Now()
		}
		if time.Since(began) > 60*time.Minute {
			t.Fatalf("index jobs still waiting after an hour: %d", n)
		}
		time.Sleep(time.Second)
	}
	qd := &qdrantAdmin{url: qurl, key: qkey}
	qd.emulateModelSize(t)
	qd.waitGreen(t)
	var docs, parts, entries int64
	_ = e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM index_docs`).Scan(&docs)
	_ = e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM index_parts`).Scan(&parts)
	_ = e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM fs_entries`).Scan(&entries)
	t.Logf("setup: index settled in %s: %d files and folders, %d index documents, %d parts, %d vectors in Qdrant",
		time.Since(began).Round(time.Second), entries, docs, parts, qd.points(t))

	// ---- the phases ----------------------------------------------------
	mon := newMonitor(t, e)
	mon.explainWords(t, e, people, vocab)
	type phaseDef struct {
		name     string
		people   int
		think    time.Duration
		noSearch bool
		// noCache: every request reads its account from the database (the
		// accounts cache off, internal/users cache.go), for comparison.
		noCache bool
	}
	var phases []phaseDef
	compare := strings.Contains(*loadExtra, "nocache")
	for _, l := range levels {
		if compare {
			phases = append(phases, phaseDef{name: fmt.Sprintf("%d people, no accounts cache", l), people: l, think: *loadThink, noCache: true})
		}
		phases = append(phases, phaseDef{name: fmt.Sprintf("%d people", l), people: l, think: *loadThink})
	}
	for _, x := range strings.Split(*loadExtra, ",") {
		switch strings.TrimSpace(x) {
		case "nosearch":
			phases = append(phases, phaseDef{name: fmt.Sprintf("%d people, no search", top), people: top, think: *loadThink, noSearch: true})
		case "flatout":
			if compare {
				phases = append(phases, phaseDef{name: "100 people, no pauses, no accounts cache", people: min(100, accounts), think: 0, noCache: true})
			}
			phases = append(phases, phaseDef{name: "100 people, no pauses", people: min(100, accounts), think: 0})
		}
	}
	for _, ph := range phases {
		e.accountCache(!ph.noCache)
		res := runPhase(t, e, mon, people[:ph.people], vocab, ph.name, ph.think, ph.noSearch, mailOn)
		raw, _ := json.Marshal(res)
		t.Logf("LOADRESULT %s", raw)
	}
}

// loadJMAP sends calls through Hearth's mail proxy.
func loadJMAP(p *lp, base string, calls ...[]any) (map[string]map[string]any, error) {
	r, raw := p.req(base, "POST", fmt.Sprintf("/api/v1/mail/accounts/%d/jmap", p.mail), map[string]any{
		"using": []string{"urn:ietf:params:jmap:core", "urn:ietf:params:jmap:mail"}, "methodCalls": calls})
	if !r.ok() {
		return nil, fmt.Errorf("jmap: %d %v %.300s", r.status, r.err, raw)
	}
	var b struct {
		Responses [][]json.RawMessage `json:"methodResponses"`
	}
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, err
	}
	out := map[string]map[string]any{}
	for _, inv := range b.Responses {
		var name, id string
		var args map[string]any
		_ = json.Unmarshal(inv[0], &name)
		_ = json.Unmarshal(inv[1], &args)
		_ = json.Unmarshal(inv[2], &id)
		if name == "error" {
			return nil, fmt.Errorf("jmap error: %v", args)
		}
		out[id] = args
	}
	return out, nil
}

// ---- Qdrant ------------------------------------------------------------

type qdrantAdmin struct{ url, key string }

func (q *qdrantAdmin) do(t *testing.T, method, path string, body any, out any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	r, _ := http.NewRequest(method, q.url+path, rd)
	r.Header.Set("api-key", q.key)
	r.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 {
		t.Fatalf("qdrant %s %s: %d %s", method, path, res.StatusCode, raw)
	}
	if out != nil {
		_ = json.Unmarshal(raw, out)
	}
}

func (q *qdrantAdmin) collections(t *testing.T) []string {
	var b struct {
		Result struct {
			Collections []struct {
				Name string `json:"name"`
			} `json:"collections"`
		} `json:"result"`
	}
	q.do(t, "GET", "/collections", nil, &b)
	var out []string
	for _, c := range b.Result.Collections {
		out = append(out, c.Name)
	}
	return out
}

// emulateModelSize: the stand-in's vectors have 256 dimensions; Qdrant's
// full-scan threshold counts kilobytes, so set it to what it is for a
// 1,024-dimension model (internal/index/tenants_test.go).
func (q *qdrantAdmin) emulateModelSize(t *testing.T) {
	for _, c := range q.collections(t) {
		q.do(t, "PATCH", "/collections/"+c, map[string]any{"hnsw_config": map[string]any{"full_scan_threshold": 2500}}, nil)
	}
}

func (q *qdrantAdmin) waitGreen(t *testing.T) {
	time.Sleep(3 * time.Second)
	deadline := time.Now().Add(20 * time.Minute)
	for _, c := range q.collections(t) {
		for {
			var b struct {
				Result struct {
					Status    string          `json:"status"`
					Optimizer json.RawMessage `json:"optimizer_status"`
				} `json:"result"`
			}
			q.do(t, "GET", "/collections/"+c, nil, &b)
			if b.Result.Status == "green" && string(b.Result.Optimizer) == `"ok"` {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("collection %s not indexed: %s", c, b.Result.Status)
			}
			time.Sleep(time.Second)
		}
	}
}

func (q *qdrantAdmin) points(t *testing.T) int64 {
	var n int64
	for _, c := range q.collections(t) {
		var b struct {
			Result struct {
				Points int64 `json:"points_count"`
			} `json:"result"`
		}
		q.do(t, "GET", "/collections/"+c, nil, &b)
		n += b.Result.Points
	}
	return n
}

// ---- what the machine does --------------------------------------------

// monitor samples Hearth's process, its pool, Postgres's sessions and the
// service containers while a phase runs.
type monitor struct {
	t          *testing.T
	e          *env
	pg         *pgx.Conn
	containers map[string]string // role -> container name
}

func newMonitor(t *testing.T, e *env) *monitor {
	m := &monitor{t: t, e: e, containers: map[string]string{}}
	conn, err := pgx.Connect(context.Background(), os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	m.pg = conn
	if _, err := conn.Exec(context.Background(), `CREATE EXTENSION IF NOT EXISTS pg_stat_statements`); err != nil {
		t.Logf("pg_stat_statements: %v", err)
	}
	for role, env := range map[string]string{"postgres": "TEST_DATABASE_URL", "valkey": "TEST_VALKEY_URL", "qdrant": "TEST_QDRANT_URL", "mail": "MAIL_TEST_JMAP_URL"} {
		u, err := url.Parse(os.Getenv(env))
		if err != nil || u.Port() == "" {
			continue
		}
		out, err := exec.Command("docker", "ps", "--filter", "publish="+u.Port(), "--format", "{{.Names}}").Output()
		if name := strings.TrimSpace(strings.Split(string(out), "\n")[0]); err == nil && name != "" {
			m.containers[role] = name
		}
	}
	t.Logf("monitoring containers: %v", m.containers)
	return m
}

type sample struct {
	hearthCores float64
	rssMB       float64
	heapMB      float64
	goroutines  int
	poolInUse   int32
	pgActive    int
	pgIdleTx    int
	pgLockWait  int
	pgLWLock    int
	pgIO        int
	hostLoad    float64
}

type cstat struct{ cpu, memMB float64 }

func cpuTime() time.Duration {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

func rssMB() float64 {
	raw, _ := os.ReadFile("/proc/self/status")
	for _, l := range strings.Split(string(raw), "\n") {
		if v, ok := strings.CutPrefix(l, "VmRSS:"); ok {
			kb, _ := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "kB")), 64)
			return kb / 1024
		}
	}
	return 0
}

func hostLoad() float64 {
	raw, _ := os.ReadFile("/proc/loadavg")
	f, _ := strconv.ParseFloat(strings.Fields(string(raw) + " 0")[0], 64)
	return f
}

// run samples until stop closes; it returns the samples and each
// container's.
func (m *monitor) run(stop <-chan struct{}) (func() ([]sample, map[string][]cstat), error) {
	var mu sync.Mutex
	var samples []sample
	cs := map[string][]cstat{}
	var wg sync.WaitGroup
	wg.Go(func() {
		lastCPU, lastAt := cpuTime(), time.Now()
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			c, now := cpuTime(), time.Now()
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			s := sample{hearthCores: float64(c-lastCPU) / float64(now.Sub(lastAt)), rssMB: rssMB(), heapMB: float64(ms.HeapInuse) / (1 << 20),
				goroutines: runtime.NumGoroutine(), poolInUse: m.e.app.Pool.Stat().AcquiredConns(), hostLoad: hostLoad()}
			lastCPU, lastAt = c, now
			rows, err := m.pg.Query(context.Background(), `SELECT state, coalesce(wait_event_type, '') FROM pg_stat_activity
				WHERE datname = current_database() AND pid <> pg_backend_pid() AND backend_type = 'client backend'`)
			if err == nil {
				for rows.Next() {
					var st, wt string
					_ = rows.Scan(&st, &wt)
					if st == "idle in transaction" {
						s.pgIdleTx++
					}
					if st == "active" {
						s.pgActive++
						switch wt {
						case "Lock":
							s.pgLockWait++
						case "LWLock":
							s.pgLWLock++
						case "IO":
							s.pgIO++
						}
					}
				}
				rows.Close()
			}
			mu.Lock()
			samples = append(samples, s)
			mu.Unlock()
		}
	})
	if len(m.containers) > 0 {
		names, roles := []string{}, map[string]string{}
		for r, n := range m.containers {
			names = append(names, n)
			roles[n] = r
		}
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				out, err := exec.Command("docker", append([]string{"stats", "--no-stream", "--format", "{{.Name}}\t{{.CPUPerc}}\t{{.MemUsage}}"}, names...)...).Output()
				if err != nil {
					time.Sleep(2 * time.Second)
					continue
				}
				for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
					f := strings.Split(l, "\t")
					if len(f) < 3 {
						continue
					}
					cpu, _ := strconv.ParseFloat(strings.TrimSuffix(f[1], "%"), 64)
					mu.Lock()
					cs[roles[f[0]]] = append(cs[roles[f[0]]], cstat{cpu: cpu / 100, memMB: parseMem(strings.TrimSpace(strings.Split(f[2], "/")[0]))})
					mu.Unlock()
				}
			}
		})
	}
	return func() ([]sample, map[string][]cstat) {
		wg.Wait()
		return samples, cs
	}, nil
}

func parseMem(s string) float64 {
	for _, u := range []struct {
		suf string
		mb  float64
	}{{"GiB", 1024}, {"MiB", 1}, {"KiB", 1.0 / 1024}, {"GB", 1000}, {"MB", 1}, {"kB", 0.001}, {"B", 1.0 / (1 << 20)}} {
		if v, ok := strings.CutSuffix(s, u.suf); ok {
			f, _ := strconv.ParseFloat(strings.TrimSpace(v), 64)
			return f * u.mb
		}
	}
	return 0
}

// ---- a phase --------------------------------------------------------------

type actionStats struct {
	N      int     `json:"n"`
	Errors int     `json:"errors"`
	P50    float64 `json:"p50"`
	P95    float64 `json:"p95"`
	P99    float64 `json:"p99"`
	Max    float64 `json:"max"`
}

type usage struct {
	Avg float64 `json:"avg"`
	Max float64 `json:"max"`
}

type phaseResult struct {
	Phase        string                  `json:"phase"`
	People       int                     `json:"people"`
	Seconds      float64                 `json:"seconds"`
	Requests     int                     `json:"requests"`
	PerSecond    float64                 `json:"perSecond"`
	Errors       int                     `json:"errors"`
	ErrorSamples []string                `json:"errorSamples,omitempty"`
	Actions      map[string]actionStats  `json:"actions"`
	HearthCores  usage                   `json:"hearthCores"`
	HearthRSS    usage                   `json:"hearthRssMB"`
	HeapMB       usage                   `json:"heapMB"`
	Goroutines   usage                   `json:"goroutines"`
	PoolInUse    usage                   `json:"poolInUse"`
	PoolMax      int32                   `json:"poolMax"`
	PoolWaitedPc float64                 `json:"poolWaitedPct"`
	PoolWaitMs   float64                 `json:"poolWaitAvgMs"`
	PgActive     usage                   `json:"pgActive"`
	PgIdleTx     usage                   `json:"pgIdleInTx"`
	Holders      []string                `json:"holders,omitempty"`
	PgLockWait   usage                   `json:"pgLockWait"`
	PgLWLock     usage                   `json:"pgLWLock"`
	PgIO         usage                   `json:"pgIO"`
	HostLoad     usage                   `json:"hostLoad"`
	Services     map[string]serviceUsage `json:"services"`
	PgCalls      int64                   `json:"pgCalls"`
	TopSQL       []topSQL                `json:"topSQL"`
}

type serviceUsage struct {
	Cores usage `json:"cores"`
	MemMB usage `json:"memMB"`
}

type topSQL struct {
	Calls   int64   `json:"calls"`
	TotalMs float64 `json:"totalMs"`
	MeanMs  float64 `json:"meanMs"`
	Rows    int64   `json:"rows"`
	Query   string  `json:"query"`
}

func usageOf[T any](xs []T, f func(T) float64) usage {
	if len(xs) == 0 {
		return usage{}
	}
	var u usage
	for _, x := range xs {
		v := f(x)
		u.Avg += v
		u.Max = max(u.Max, v)
	}
	u.Avg /= float64(len(xs))
	return u
}

// lAction is one thing a person does; do reports whether it went well.
type lAction struct {
	name   string
	weight int
	search bool
	mail   bool
	do     func(p *lp, r *mrand.Rand) lresult
}

func runPhase(t *testing.T, e *env, mon *monitor, crowd []*lp, vocab []string, name string, think time.Duration, noSearch, mailOn bool) phaseResult {
	ctx := context.Background()
	b := e.base
	z := newZipf(vocab, 31337)
	var zmu sync.Mutex
	query := func(r *mrand.Rand) string {
		zmu.Lock()
		defer zmu.Unlock()
		// Searches people make: one or two words, mostly not the commonest.
		q := vocab[10+r.IntN(1500)]
		if r.IntN(2) == 0 {
			q += " " + z.next()
		}
		return url.QueryEscape(q)
	}
	get := func(p *lp, path string) lresult { r, _ := p.req(b, "GET", path, nil); return r }
	actions := []lAction{
		{name: "folder", weight: 22, do: func(p *lp, r *mrand.Rand) lresult {
			return get(p, "/api/v1/files/list?path="+url.QueryEscape(p.dirs[r.IntN(len(p.dirs))]))
		}},
		{name: "folder of 2,000", weight: 6, do: func(p *lp, r *mrand.Rand) lresult {
			return get(p, "/api/v1/files/list?path="+url.QueryEscape(p.big))
		}},
		{name: "folder of 8,000", weight: 2, do: func(p *lp, r *mrand.Rand) lresult {
			if p.huge == "" {
				return get(p, "/api/v1/files/list?path="+url.QueryEscape(p.big))
			}
			return get(p, "/api/v1/files/list?path="+url.QueryEscape(p.huge))
		}},
		{name: "open file", weight: 14, do: func(p *lp, r *mrand.Rand) lresult {
			return get(p, "/api/v1/files/content?path="+url.QueryEscape(p.docs[r.IntN(len(p.docs))]))
		}},
		{name: "search (both)", weight: 8, search: true, do: func(p *lp, r *mrand.Rand) lresult {
			return get(p, "/api/v1/index/search?limit=10&q="+query(r))
		}},
		{name: "search (words)", weight: 2, search: true, do: func(p *lp, r *mrand.Rand) lresult {
			return get(p, "/api/v1/index/search?limit=10&match=words&q="+query(r))
		}},
		{name: "search (meaning)", weight: 2, search: true, do: func(p *lp, r *mrand.Rand) lresult {
			return get(p, "/api/v1/index/search?limit=10&match=meaning&q="+query(r))
		}},
		{name: "file names", weight: 3, search: true, do: func(p *lp, r *mrand.Rand) lresult {
			return get(p, "/api/v1/files/search?limit=8&q=doc-0"+strconv.Itoa(r.IntN(4)))
		}},
		{name: "Copilot chats", weight: 8, do: func(p *lp, r *mrand.Rand) lresult {
			return get(p, "/api/v1/copilot/chats")
		}},
		{name: "Copilot turn", weight: 2, do: func(p *lp, r *mrand.Rand) lresult {
			res, _ := p.req(b, "POST", "/api/v1/copilot/send", map[string]any{"chat": 0, "text": "Summarise what I wrote about " + vocab[r.IntN(200)]})
			return res
		}},
		{name: "Talk rooms", weight: 5, do: func(p *lp, r *mrand.Rand) lresult {
			return get(p, "/api/v1/talk/rooms")
		}},
		{name: "Talk messages", weight: 8, do: func(p *lp, r *mrand.Rand) lresult {
			return get(p, fmt.Sprintf("/api/v1/talk/rooms/%d/messages?limit=50", p.room))
		}},
		{name: "Talk send", weight: 5, do: func(p *lp, r *mrand.Rand) lresult {
			res, _ := p.req(b, "POST", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", p.room),
				map[string]any{"body": plainBody(p.room, p.id, 1, 0, `{"v":1,"text":`+jsonString(vocab[r.IntN(400)]+" "+vocab[r.IntN(400)])+`}`)})
			return res
		}},
		{name: "mail list", weight: 8, mail: true, do: func(p *lp, r *mrand.Rand) lresult {
			res, _ := p.req(b, "POST", fmt.Sprintf("/api/v1/mail/accounts/%d/jmap", p.mail), map[string]any{
				"using": []string{"urn:ietf:params:jmap:core", "urn:ietf:params:jmap:mail"},
				"methodCalls": []any{
					[]any{"Email/query", map[string]any{"accountId": p.jacct, "filter": map[string]any{"inMailbox": p.inbox},
						"sort": []map[string]any{{"property": "receivedAt", "isAscending": false}}, "limit": 50}, "q"},
					[]any{"Email/get", map[string]any{"accountId": p.jacct, "#ids": map[string]any{"resultOf": "q", "name": "Email/query", "path": "/ids"},
						"properties": []string{"subject", "from", "preview", "receivedAt", "keywords"}}, "g"},
				}})
			return res
		}},
	}
	var pick []int
	for i, a := range actions {
		if (noSearch && a.search) || (a.mail && !mailOn) {
			continue
		}
		for range a.weight {
			pick = append(pick, i)
		}
	}

	// Postgres's statement counts from here.
	_, _ = mon.pg.Exec(ctx, `SELECT pg_stat_statements_reset()`)
	pool0 := e.app.Pool.Stat()

	var recording atomic.Bool
	var mu sync.Mutex
	lat := map[string][]time.Duration{}
	errs := map[string]int{}
	var samplesErr []string
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i, p := range crowd {
		// The event stream, open as in a browser tab.
		wg.Go(func() {
			sctx, cancel := context.WithCancel(ctx)
			defer cancel()
			go func() { <-stop; cancel() }()
			req, _ := http.NewRequestWithContext(sctx, "GET", b+"/api/v1/events", nil)
			res, err := p.hc.Do(req)
			if err != nil {
				return
			}
			defer res.Body.Close()
			sc := bufio.NewScanner(res.Body)
			sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
			for sc.Scan() {
			}
		})
		wg.Go(func() {
			r := mrand.New(mrand.NewPCG(uint64(i), uint64(time.Now().UnixNano())))
			// People do not all start in the same millisecond.
			select {
			case <-stop:
				return
			case <-time.After(time.Duration(r.Int64N(int64(2 * time.Second)))):
			}
			for {
				select {
				case <-stop:
					return
				default:
				}
				a := actions[pick[r.IntN(len(pick))]]
				start := time.Now()
				res := a.do(p, r)
				d := time.Since(start)
				if recording.Load() {
					mu.Lock()
					lat[a.name] = append(lat[a.name], d)
					if !res.ok() {
						errs[a.name]++
						if len(samplesErr) < 10 {
							samplesErr = append(samplesErr, fmt.Sprintf("%s: %d %v", a.name, res.status, res.err))
						}
					}
					mu.Unlock()
				}
				if think > 0 {
					select {
					case <-stop:
						return
					case <-time.After(time.Duration(float64(think) * (0.5 + r.Float64()))):
					}
				}
			}
		})
	}
	time.Sleep(10 * time.Second)
	monStop := make(chan struct{})
	collect, _ := mon.run(monStop)
	recording.Store(true)
	pool1 := e.app.Pool.Stat()
	began := time.Now()
	// Half way: what the goroutines touching the database are doing.
	time.Sleep(time.Duration(*loadSecs) * time.Second / 2)
	holders := dbGoroutines()
	time.Sleep(time.Duration(*loadSecs)*time.Second - time.Since(began))
	recording.Store(false)
	took := time.Since(began)
	pool2 := e.app.Pool.Stat()
	close(monStop)
	close(stop)
	wg.Wait()
	samples, cs := collect()
	_ = pool0

	res := phaseResult{Phase: name, People: len(crowd), Seconds: took.Seconds(), Actions: map[string]actionStats{}, Services: map[string]serviceUsage{},
		ErrorSamples: samplesErr, PoolMax: pool2.MaxConns(), Holders: holders}
	var order []string
	for _, a := range actions {
		ds := lat[a.name]
		if len(ds) == 0 {
			continue
		}
		order = append(order, a.name)
		sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
		q := func(f float64) float64 { return ms(ds[min(len(ds)-1, int(float64(len(ds))*f))]) }
		res.Actions[a.name] = actionStats{N: len(ds), Errors: errs[a.name], P50: q(0.5), P95: q(0.95), P99: q(0.99), Max: ms(ds[len(ds)-1])}
		res.Requests += len(ds)
		res.Errors += errs[a.name]
	}
	res.PerSecond = float64(res.Requests) / took.Seconds()
	res.HearthCores = usageOf(samples, func(s sample) float64 { return s.hearthCores })
	res.HearthRSS = usageOf(samples, func(s sample) float64 { return s.rssMB })
	res.HeapMB = usageOf(samples, func(s sample) float64 { return s.heapMB })
	res.Goroutines = usageOf(samples, func(s sample) float64 { return float64(s.goroutines) })
	res.PoolInUse = usageOf(samples, func(s sample) float64 { return float64(s.poolInUse) })
	res.PgActive = usageOf(samples, func(s sample) float64 { return float64(s.pgActive) })
	res.PgIdleTx = usageOf(samples, func(s sample) float64 { return float64(s.pgIdleTx) })
	res.PgLockWait = usageOf(samples, func(s sample) float64 { return float64(s.pgLockWait) })
	res.PgLWLock = usageOf(samples, func(s sample) float64 { return float64(s.pgLWLock) })
	res.PgIO = usageOf(samples, func(s sample) float64 { return float64(s.pgIO) })
	res.HostLoad = usageOf(samples, func(s sample) float64 { return s.hostLoad })
	if n := pool2.AcquireCount() - pool1.AcquireCount(); n > 0 {
		res.PoolWaitedPc = 100 * float64(pool2.EmptyAcquireCount()-pool1.EmptyAcquireCount()) / float64(n)
		res.PoolWaitMs = ms(pool2.AcquireDuration()-pool1.AcquireDuration()) / float64(n)
	}
	for role, xs := range cs {
		res.Services[role] = serviceUsage{Cores: usageOf(xs, func(c cstat) float64 { return c.cpu }), MemMB: usageOf(xs, func(c cstat) float64 { return c.memMB })}
	}
	rows, err := mon.pg.Query(ctx, `SELECT calls, total_exec_time, mean_exec_time, rows, regexp_replace(query, '\s+', ' ', 'g')
		FROM pg_stat_statements WHERE dbid = (SELECT oid FROM pg_database WHERE datname = current_database())
		ORDER BY total_exec_time DESC LIMIT 15`)
	if err == nil {
		for rows.Next() {
			var s topSQL
			_ = rows.Scan(&s.Calls, &s.TotalMs, &s.MeanMs, &s.Rows, &s.Query)
			if len(s.Query) > 160 {
				s.Query = s.Query[:160]
			}
			res.TopSQL = append(res.TopSQL, s)
		}
		rows.Close()
		_ = mon.pg.QueryRow(ctx, `SELECT coalesce(sum(calls), 0)::bigint FROM pg_stat_statements
			WHERE dbid = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&res.PgCalls)
	}

	// The table people read.
	t.Logf("== %s: %d requests in %.0f s (%.0f a second), %d errors", name, res.Requests, took.Seconds(), res.PerSecond, res.Errors)
	t.Logf("   %-18s %7s %7s %9s %9s %9s %9s", "action", "n", "errors", "p50 ms", "p95 ms", "p99 ms", "max ms")
	for _, a := range order {
		s := res.Actions[a]
		t.Logf("   %-18s %7d %7d %9.1f %9.1f %9.1f %9.1f", a, s.N, s.Errors, s.P50, s.P95, s.P99, s.Max)
	}
	t.Logf("   Hearth (with the load's clients): %.2f cores avg, %.2f max; RSS %.0f MB max; heap %.0f MB max; goroutines %.0f max",
		res.HearthCores.Avg, res.HearthCores.Max, res.HearthRSS.Max, res.HeapMB.Max, res.Goroutines.Max)
	t.Logf("   pool: %d max, in use %.1f avg %.0f max; %.1f%% of acquires waited, %.2f ms avg wait",
		res.PoolMax, res.PoolInUse.Avg, res.PoolInUse.Max, res.PoolWaitedPc, res.PoolWaitMs)
	t.Logf("   Postgres sessions idle in a transaction %.1f avg %.0f max", res.PgIdleTx.Avg, res.PgIdleTx.Max)
	for _, h := range res.Holders {
		t.Logf("   goroutines: %s", h)
	}
	t.Logf("   Postgres sessions active %.1f avg %.0f max; waiting on locks %.1f avg %.0f max; LWLock %.1f; IO %.1f; %d statements (%.1f a request)",
		res.PgActive.Avg, res.PgActive.Max, res.PgLockWait.Avg, res.PgLockWait.Max, res.PgLWLock.Avg, res.PgIO.Avg, res.PgCalls, float64(res.PgCalls)/max(1, float64(res.Requests)))
	for role, s := range res.Services {
		t.Logf("   %-8s %.2f cores avg, %.2f max; %.0f MB max", role, s.Cores.Avg, s.Cores.Max, s.MemMB.Max)
	}
	t.Logf("   host load %.1f avg, %.1f max", res.HostLoad.Avg, res.HostLoad.Max)
	for _, s := range res.TopSQL {
		t.Logf("   sql %8d calls %9.0f ms total %7.2f ms mean: %s", s.Calls, s.TotalMs, s.MeanMs, s.Query)
	}
	for _, s := range samplesErr {
		t.Logf("   error: %s", s)
	}
	// Between phases the server comes to rest.
	time.Sleep(5 * time.Second)
	return res
}

// dbGoroutines groups the goroutines that are inside the database driver
// by where Hearth called it from: those waiting for a connection of the
// pool ("waiting for the pool") and those holding one (the rest), the
// largest groups first.
func dbGoroutines() []string {
	var buf bytes.Buffer
	_ = pprof.Lookup("goroutine").WriteTo(&buf, 1)
	counts := map[string]int{}
	for _, g := range strings.Split(buf.String(), "\n\n") {
		lines := strings.Split(g, "\n")
		if len(lines) < 2 || !strings.Contains(g, "jackc/") {
			continue
		}
		n, _ := strconv.Atoi(strings.Fields(lines[0] + " 0")[0])
		state := "holding"
		if strings.Contains(g, "puddle") || strings.Contains(g, "(*Pool).Acquire") {
			state = "waiting for the pool"
		}
		at := ""
		for _, l := range lines[1:] {
			f := strings.Fields(strings.TrimPrefix(strings.TrimSpace(l), "#"))
			if len(f) >= 2 && strings.HasPrefix(f[1], "hearth/internal/") && !strings.Contains(f[1], "_test") {
				at = strings.Split(f[1], "+")[0]
				break
			}
		}
		if at == "" {
			continue
		}
		counts[state+" at "+at] += n
	}
	var out []string
	for k, n := range counts {
		out = append(out, fmt.Sprintf("%5d %s", n, k))
	}
	sort.Slice(out, func(i, j int) bool { return out[i] > out[j] })
	return out[:min(len(out), 12)]
}

// explainWords logs the plans Postgres runs the word finder with on this
// data, for a person with a heavy share of folders and two ordinary
// ones: auto_explain logs every statement's plan for a moment (the test
// server only), and the word finder's are read back from the server's
// log.
func (m *monitor) explainWords(t *testing.T, e *env, people []*lp, vocab []string) {
	ctx := context.Background()
	name := m.containers["postgres"]
	if name == "" {
		t.Log("explain: no Postgres container found; plans not logged")
		return
	}
	set := func(v string) {
		if _, err := m.pg.Exec(ctx, `ALTER SYSTEM SET auto_explain.log_min_duration = `+v); err != nil {
			t.Fatal(err)
		}
		if _, err := m.pg.Exec(ctx, `SELECT pg_reload_conf()`); err != nil {
			t.Fatal(err)
		}
		time.Sleep(500 * time.Millisecond)
	}
	since := time.Now().UTC().Format(time.RFC3339)
	set("0")
	for _, p := range []*lp{people[0], people[len(people)/2], people[len(people)-1]} {
		q := url.QueryEscape(vocab[200] + " " + vocab[900])
		if r, raw := p.req(e.base, "GET", "/api/v1/index/search?limit=10&match=words&q="+q, nil); !r.ok() {
			t.Fatalf("explain search: %d %v %s", r.status, r.err, raw)
		}
	}
	set("'500ms'")
	out, err := exec.Command("docker", "logs", "--since", since, name).CombinedOutput()
	if err != nil {
		t.Logf("explain: docker logs: %v", err)
		return
	}
	// A plan is the log entry that begins with "duration:" up to the next
	// entry; the word finder's reads index_parts through unnest.
	var block []string
	shown := 0
	flush := func() {
		text := strings.Join(block, "\n")
		if shown < 3 && strings.Contains(text, "unnest") && strings.Contains(text, "index_parts") {
			t.Logf("explain: word finder plan %d:\n%s", shown+1, text)
			shown++
		}
		block = block[:0]
	}
	for _, l := range strings.Split(string(out), "\n") {
		if strings.Contains(l, "LOG:") {
			flush()
		}
		if len(block) < 80 {
			block = append(block, l)
		}
	}
	flush()
	if shown == 0 {
		t.Log("explain: no word finder plan in the log")
	}
}
