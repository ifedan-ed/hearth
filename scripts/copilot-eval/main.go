// Command copilot-eval is the Copilot's evaluation (docs/copilot-v2.md,
// C1 and C7; docs/bench/copilot-eval/README.md): it builds the corpus,
// loads it into a test Hearth, asks the questions through the Copilot,
// scores the answers, and counts the model calls on the way. Normally
// run through scripts/eval-copilot.sh, which starts the throwaway
// servers around it.
//
//	copilot-eval questions                 write docs/bench/copilot-eval/questions.json
//	copilot-eval gen DIR                   write the corpus's files under DIR, with manifest.json
//	copilot-eval load    -url U -admin-password P -password P [-imap H:P] [-slice N] [-wait-index]
//	copilot-eval retrieval -url U -password P -arm N [-reranker R] [-embed M] [-slice N] -out FILE
//	copilot-eval answers -url U -password P -arm N [-reranker R] -model M -proxy-log F -out FILE
//	copilot-eval proxy   -listen A -upstream U -key-file F -log F
//	copilot-eval report  FILE...           each run's table, then the runs side by side
//	copilot-eval check   -thresholds F FILE   fail when a run scores under its floors
//	copilot-eval seed-chat -db URL -user NAME -messages N   a long chat, for the speed spec
//	copilot-eval lexbench -db URL -qdrant URL -qdrant-key K   word finders compared (Postgres, Qdrant BM25)
//	copilot-eval cutoffbench -model M [-litellm U] -key-file F   the meaning cutoff calibrated for an embedding model
//	copilot-eval general -url U -login L -password P -out FILE [-label L] [-models all|a,b] [-width N] [-wait D] [-admin-password P [-allow-models a,b] [-web-search T]]
//	                                       general questions answered without the person's data (general/)
//	copilot-eval general-report [-asked T] [-skip WORD] FILE...  the runs scored again, one line per model
//	copilot-eval extractbench              the content index's Go reader on the corpus's files (the baseline of step S2e)
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/extract"
	"hearth/internal/index"
	"hearth/internal/preview"
	"hearth/scripts/copilot-eval/corpus"
	"hearth/scripts/copilot-eval/cutoffbench"
	"hearth/scripts/copilot-eval/general"
	"hearth/scripts/copilot-eval/lexbench"
	"hearth/scripts/copilot-eval/load"
	"hearth/scripts/copilot-eval/run"
)

func main() {
	if len(os.Args) < 2 {
		fail("usage: copilot-eval questions|gen|load|retrieval|answers|proxy|report|check|seed-chat ...")
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "questions":
		err = questions()
	case "gen":
		if len(args) != 1 {
			fail("usage: copilot-eval gen DIR")
		}
		err = gen(args[0])
	case "load":
		err = loadCmd(args)
	case "retrieval", "answers":
		err = runCmd(cmd, args)
	case "proxy":
		err = proxyCmd(args)
	case "report":
		err = report(args)
	case "check":
		err = check(args)
	case "seed-chat":
		err = seedChat(args)
	case "lexbench":
		err = lexbenchCmd(args)
	case "cutoffbench":
		err = cutoffbenchCmd(args)
	case "general":
		err = generalCmd(args)
	case "general-report":
		err = generalReport(args)
	case "extractbench":
		err = extractBench()
	default:
		fail("unknown command " + cmd)
	}
	if err != nil {
		fail(err.Error())
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "copilot-eval:", msg)
	os.Exit(1)
}

func logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, time.Now().Format("15:04:05")+" "+format+"\n", args...)
}

// repoFile is a path from the repository's top (the command runs from
// there or from web/).
func repoFile(p string) string {
	for _, dir := range []string{".", ".."} {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return filepath.Join(dir, p)
		}
	}
	return p
}

func questions() error {
	raw, err := corpus.QuestionsJSON(corpus.Build())
	if err != nil {
		return err
	}
	return os.WriteFile(repoFile("docs/bench/copilot-eval/questions.json"), raw, 0o644)
}

// gen writes every file as it is uploaded, by owner, and the manifest
// (every document with its text) for inspection and the offline check.
func gen(dir string) error {
	c := corpus.Build()
	for _, d := range c.Docs {
		var p string
		switch d.Kind {
		case "file":
			p = filepath.Join(dir, strings.ReplaceAll(d.Owner, ":", "-"), d.Path)
		case "mail":
			p = filepath.Join(dir, "mail", d.ID+".eml")
		default:
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, d.Bytes(), 0o644); err != nil {
			return err
		}
	}
	for _, nb := range corpus.Notebooks {
		if err := os.WriteFile(filepath.Join(dir, "notes-"+nb+".zip"), corpus.NotesZip(c.Docs, nb), 0o644); err != nil {
			return err
		}
	}
	_ = os.WriteFile(filepath.Join(dir, "calendar.ics"), corpus.Calendar(c.Docs), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "contacts.vcf"), corpus.AddressBook(c.Docs), 0o644)
	return writeJSON(filepath.Join(dir, "manifest.json"), c.Docs)
}

// sliced is the corpus, or its CI slice.
func sliced(n int) *corpus.Corpus {
	c := corpus.Build()
	if n > 0 {
		return c.Slice(n)
	}
	return c
}

func loadCmd(args []string) error {
	fs := flag.NewFlagSet("load", flag.ExitOnError)
	url := fs.String("url", "", "the Hearth under test (http://localhost:PORT)")
	adminPw := fs.String("admin-password", "", "the admin's password (user admin)")
	pw := fs.String("password", "", "the test accounts' password")
	imap := fs.String("imap", "", "the test mailbox server, host:port (empty: no mail)")
	slice := fs.Int("slice", 0, "load only a slice of this many documents (CI)")
	waitIndex := fs.Bool("wait-index", false, "wait until the content index has read everything (arms 2 to 5)")
	hard := fs.Bool("hard", false, "add the hard cases' messages and events (corpus.WithHard)")
	_ = fs.Parse(args)
	c := sliced(*slice)
	if *hard {
		c = c.WithHard()
	}
	start := time.Now()
	set := load.Settings{Base: *url, AdminLogin: "admin", AdminPassword: *adminPw, Password: *pw, IMAP: *imap, Log: logf}
	err := load.Load(set, c)
	logf("loaded %d documents in %v", len(c.Docs), time.Since(start).Round(time.Second))
	if err != nil || !*waitIndex {
		return err
	}
	loaded := time.Now()
	busy, err := load.NewSampler(set)
	if err != nil {
		return err
	}
	st, err := load.WaitIndex(set, 2*time.Hour, busy)
	logf("content index done %v after the load (%v from the start): %d documents ready, %d waiting, %d not indexed, %d failed, %d parts, %d with vectors",
		time.Since(loaded).Round(time.Second), time.Since(start).Round(time.Second), st.Ready, st.Waiting, st.Skipped, st.Failed, st.Parts, st.WithVectors)
	if err != nil {
		return err
	}
	// The same requests with the index idle, as many times.
	idle, err := load.NewSampler(set)
	if err != nil {
		return err
	}
	for range len(busy.Listing) {
		if err := idle.Sample(); err != nil {
			return err
		}
	}
	for _, x := range []struct {
		name       string
		busy, idle []time.Duration
	}{{"Files listing", busy.Listing, idle.Listing}, {"Copilot first word (server)", busy.FirstMs, idle.FirstMs}} {
		b50, b95 := load.P95(x.busy)
		i50, i95 := load.P95(x.idle)
		logf("%s, %d samples: while indexing p50 %v p95 %v; idle p50 %v p95 %v", x.name, len(x.busy), b50, b95, i50, i95)
	}
	found, err := load.SaveToFindable(set, 5)
	f50, fmax := load.P95(found)
	logf("save to findable, %d files: median %v, slowest %v", len(found), f50.Round(10*time.Millisecond), fmax.Round(10*time.Millisecond))
	return err
}

func runCmd(mode string, args []string) error {
	fs := flag.NewFlagSet(mode, flag.ExitOnError)
	url := fs.String("url", "", "the Hearth under test")
	pw := fs.String("password", "", "Ada's password")
	armN := fs.Int("arm", 1, "the arm (1 to 5)")
	reranker := fs.String("reranker", "none", "none, or a LiteLLM rerank model (arms 4 and 5)")
	embedModel := fs.String("embed", "", "the content index's embedding model (recorded; arms 2 to 5)")
	slice := fs.Int("slice", 0, "the slice loaded (CI)")
	model := fs.String("model", "", "the chat model answering (answers runs; recorded)")
	proxyLog := fs.String("proxy-log", "", "the counting proxy's log (answers runs)")
	out := fs.String("out", "", "the results file")
	hard := fs.Bool("hard", false, "ask the hard cases instead of the 130 questions (corpus.WithHard)")
	_ = fs.Parse(args)
	arm, err := run.ArmN(*armN)
	if err != nil {
		return err
	}
	rr, err := run.RerankerOf(*reranker)
	if err != nil {
		return err
	}
	if rr.Model != "none" && !arm.Reranks() {
		return fmt.Errorf("arm %d does not rerank; run it with -reranker none", arm.N)
	}
	model2 := rr.Model
	if model2 == "none" {
		model2 = ""
	}
	if err := run.SetReranker(model2); err != nil {
		return err
	}
	c := sliced(*slice)
	if *hard {
		c = c.WithHard()
	}
	ada, err := load.SignIn(*url, load.AdaUser, *pw)
	if err != nil {
		return err
	}
	r := &run.Run{Date: time.Now().Format("2006-01-02"), Arm: arm.N, ArmName: arm.Name, Reranker: rr.Model, Embed: *embedModel, Mode: mode, Slice: *slice, Load: loadAvg()}
	var results []run.Result
	ctx := context.Background()
	if mode == "retrieval" {
		results, err = run.Retrieval(ctx, ada, c, arm, logf)
	} else {
		if *model == "" || *proxyLog == "" {
			return fmt.Errorf("an answers run needs -model and -proxy-log")
		}
		r.Model = *model
		results, err = run.Answers(ctx, ada, c, func(from, to time.Time) run.Usage { return run.ReadUsage(*proxyLog, from, to) }, logf)
	}
	if err != nil {
		return err
	}
	r.Load += " to " + loadAvg()
	r.Results = results
	r.Summary = run.Summarise(c, results, mode == "answers")
	fmt.Println(r.Table())
	return r.Write(*out)
}

func proxyCmd(args []string) error {
	fs := flag.NewFlagSet("proxy", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:0", "where Hearth reaches it")
	upstream := fs.String("upstream", "", "LiteLLM")
	keyFile := fs.String("key-file", "", "a LiteLLM key, to read the models' prices")
	logPath := fs.String("log", "", "the log to write")
	_ = fs.Parse(args)
	key, err := os.ReadFile(*keyFile)
	if err != nil {
		return err
	}
	p, err := run.NewProxy(*upstream, *logPath, strings.TrimSpace(string(key)))
	if err != nil {
		return err
	}
	logf("counting proxy on %s for %s", *listen, *upstream)
	return http.ListenAndServe(*listen, p)
}

func report(files []string) error {
	var runs []*run.Run
	for _, f := range files {
		r, err := run.ReadRun(f)
		if err != nil {
			return err
		}
		fmt.Println(r.Table())
		runs = append(runs, r)
	}
	if len(runs) > 1 {
		fmt.Println(run.Compare(runs))
	}
	return nil
}

// loadAvg is the server's one-minute load average.
func loadAvg() string {
	raw, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return "unknown"
	}
	return strings.Fields(string(raw))[0]
}

// lexbenchCmd compares the word finders on the corpus (lexbench) in a
// throwaway Postgres and Qdrant.
func lexbenchCmd(args []string) error {
	fs := flag.NewFlagSet("lexbench", flag.ExitOnError)
	dbURL := fs.String("db", "", "a throwaway Postgres")
	qURL := fs.String("qdrant", "", "a throwaway Qdrant")
	qKey := fs.String("qdrant-key", "", "its key")
	_ = fs.Parse(args)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, *dbURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	rows, parts, err := lexbench.Run(ctx, pool, *qURL, *qKey, corpus.Build())
	if err != nil {
		return err
	}
	fmt.Printf("%d parts; recall at 10 / MRR by category\n\n%s", parts, lexbench.Table(rows))
	return nil
}

// cutoffbenchCmd calibrates the meaning cutoff for one embedding model
// (cutoffbench) and prints the table for docs/performance.md.
func cutoffbenchCmd(args []string) error {
	fs := flag.NewFlagSet("cutoffbench", flag.ExitOnError)
	model := fs.String("model", "", "the embedding model's LiteLLM name")
	url := fs.String("litellm", "http://127.0.0.1:4000", "LiteLLM")
	keyFile := fs.String("key-file", "", "a file holding a LiteLLM key")
	_ = fs.Parse(args)
	if *model == "" || *keyFile == "" {
		return errors.New("cutoffbench needs -model and -key-file")
	}
	key, err := os.ReadFile(*keyFile)
	if err != nil {
		return err
	}
	res, err := cutoffbench.Run(context.Background(), *url, strings.TrimSpace(string(key)), *model, corpus.Build())
	if err != nil {
		return err
	}
	fmt.Print(res.Table())
	return nil
}

// extractBench reads every file of the corpus with the content index's
// Go reader (internal/extract, PDFs through PDFium), one at a time as one
// slot of the index lane does, and prints documents and megabytes a
// minute by format, and the process's peak memory: the baseline a Rust
// reader (step S2e) is measured against.
func extractBench() error {
	ctx := context.Background()
	pdfs := preview.New(preview.Config{})
	defer pdfs.Close()
	r := index.GoReader{X: extract.New(pdfs)}
	type agg struct {
		n     int
		bytes int64
		took  time.Duration
	}
	by := map[string]*agg{}
	all := &agg{}
	// PDFium compiles its WebAssembly on first use: not counted.
	if _, err := r.Read(ctx, "warm.pdf", "application/pdf", corpusFirstPDF()); err != nil {
		return err
	}
	for _, d := range corpus.Build().Docs {
		if d.Kind != "file" {
			continue
		}
		data := d.Bytes()
		name := filepath.Base(d.Path)
		start := time.Now()
		_, err := r.Read(ctx, name, mime.TypeByExtension(filepath.Ext(name)), data)
		took := time.Since(start)
		if err != nil && !errors.Is(err, extract.ErrUnsupported) {
			return fmt.Errorf("%s: %w", d.Path, err)
		}
		a := by[d.Format]
		if a == nil {
			a = &agg{}
			by[d.Format] = a
		}
		for _, x := range []*agg{a, all} {
			x.n++
			x.bytes += int64(len(data))
			x.took += took
		}
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	fmt.Println("| Format | Files | MB | Docs a minute | MB a minute |\n| --- | --- | --- | --- | --- |")
	formats := make([]string, 0, len(by))
	for f := range by {
		formats = append(formats, f)
	}
	sort.Strings(formats)
	row := func(name string, a *agg) {
		min := a.took.Minutes()
		fmt.Printf("| %s | %d | %.1f | %.0f | %.1f |\n", name, a.n, float64(a.bytes)/(1<<20), float64(a.n)/min, float64(a.bytes)/(1<<20)/min)
	}
	for _, f := range formats {
		row(f, by[f])
	}
	row("all", all)
	fmt.Printf("\nheap at most %.0f MB (Go's figure; PDFium's WebAssembly memory included)\n", float64(ms.HeapSys)/(1<<20))
	return nil
}

// corpusFirstPDF is the corpus's first PDF, to warm PDFium.
func corpusFirstPDF() []byte {
	for _, d := range corpus.Build().Docs {
		if d.Format == "pdf" {
			return d.Bytes()
		}
	}
	return nil
}

// generalCmd runs the general-questions evaluation (package general) as
// one account of the Hearth at url: its files uploaded, a wait for the
// content index to read them, every question asked with each model
// named (-models: "" the person's default, "all" every chat model the
// admins allow, or a comma-separated list), the results written to out
// as JSON (by model) and the tables printed.
func generalCmd(args []string) error {
	fs := flag.NewFlagSet("general", flag.ExitOnError)
	url := fs.String("url", "", "the Hearth to ask (a test server, or live with a temporary account)")
	login := fs.String("login", "", "the account")
	pw := fs.String("password", "", "its password (read from GENERAL_PASSWORD when empty)")
	out := fs.String("out", "", "where the results go (JSON)")
	label := fs.String("label", "Run", "the table's first heading (before, after)")
	models := fs.String("models", "", `"" the person's model, "all" every allowed chat model, or a list a,b`)
	width := fs.Int("width", 6, "questions asked at once")
	wait := fs.Duration("wait", 90*time.Second, "how long the content index gets to read the files before the questions")
	adminPw := fs.String("admin-password", "", "a test server's admin password: the account is made first (never on live)")
	allow := fs.String("allow-models", "", "with -admin-password: let people choose these chat models (a,b)")
	webTool := fs.String("web-search", "", "with -admin-password: the model proxy's search tool for the web")
	_ = fs.Parse(args)
	if *pw == "" {
		*pw = os.Getenv("GENERAL_PASSWORD")
	}
	if *url == "" || *login == "" || *pw == "" || *out == "" {
		return errors.New("general needs -url, -login, a password and -out")
	}
	if *adminPw != "" {
		admin, err := load.SignIn(*url, "admin", *adminPw)
		if err != nil {
			return err
		}
		if err := admin.JSON("POST", "/api/v1/admin/users", map[string]any{"username": *login, "displayName": "Eval Person", "password": *pw}, nil); err != nil {
			return err
		}
		if *allow != "" {
			if err := admin.JSON("PUT", "/api/v1/admin/copilot/people-models", map[string]any{"models": strings.Split(*allow, ","), "imageModels": []string{}}, nil); err != nil {
				return err
			}
		}
		if *webTool != "" {
			if err := admin.JSON("PUT", "/api/v1/admin/copilot/web-search", map[string]string{"tool": *webTool}, nil); err != nil {
				return err
			}
		}
	}
	c, err := load.SignIn(*url, *login, *pw)
	if err != nil {
		return err
	}
	list := []string{""}
	switch *models {
	case "":
	case "all":
		var m struct {
			Models []string `json:"models"`
		}
		if err := c.JSON("GET", "/api/v1/copilot/models", nil, &m); err != nil {
			return err
		}
		list = m.Models
	default:
		list = strings.Split(*models, ",")
	}
	readerID, err := general.Setup(c)
	if err != nil {
		return err
	}
	logf("files uploaded; waiting %v for the content index", *wait)
	time.Sleep(*wait)
	// The account has no zone of its own: its Copilot works in UTC.
	now := func() time.Time { return time.Now().UTC() }
	runs := map[string][]general.Result{}
	for _, m := range list {
		start := time.Now()
		rs := general.Run(context.Background(), c, readerID, m, now, *width, logf)
		name := m
		if name == "" && len(rs) > 0 {
			name = rs[0].Model
		}
		runs[name] = rs
		logf("%s: %d questions in %v", name, len(rs), time.Since(start).Round(time.Second))
		fmt.Print(general.Table(*label+", "+name, rs) + "\n")
		if err := writeJSON(*out, runs); err != nil {
			return err
		}
	}
	fmt.Print(general.Summary(*label, runs))
	return nil
}

// generalReport scores general-questions runs again with the scorer as it
// is now and prints one line per model (each file's runs labelled by its
// name). -asked is the time to judge the dates by for results recorded
// before the time was kept; -skip leaves out models whose name holds the
// word.
func generalReport(args []string) error {
	fs := flag.NewFlagSet("general-report", flag.ExitOnError)
	askedAt := fs.String("asked", "", "for results without their time: when they were asked (RFC 3339)")
	skip := fs.String("skip", "", "leave out models whose name holds this word")
	_ = fs.Parse(args)
	var at time.Time
	if *askedAt != "" {
		t, err := time.Parse(time.RFC3339, *askedAt)
		if err != nil {
			return err
		}
		at = t
	}
	for _, f := range fs.Args() {
		raw, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		runs := map[string][]general.Result{}
		if err := json.Unmarshal(raw, &runs); err != nil {
			// A run of one model (the first runs' format): a list.
			var rs []general.Result
			if err2 := json.Unmarshal(raw, &rs); err2 != nil {
				return fmt.Errorf("%s: %w", f, err)
			}
			name := "default"
			if len(rs) > 0 && rs[0].Model != "" {
				name = rs[0].Model
			}
			runs[name] = rs
		}
		for m, rs := range runs {
			if *skip != "" && strings.Contains(m, *skip) {
				delete(runs, m)
				continue
			}
			for i := range rs {
				if rs[i].Asked.IsZero() {
					rs[i].Asked = at
				}
			}
			general.Rescore(rs)
		}
		fmt.Print(general.Summary(filepath.Base(f), runs) + "\n")
	}
	return nil
}
