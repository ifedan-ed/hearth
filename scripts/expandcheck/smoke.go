package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// smokeResult is what one run of the smoke saw, written as JSON so the
// run on the previous release's own schema (the baseline) and the run on
// the new schema can be compared: the same binary doing the same things,
// so any difference is the schema's.
type smokeResult struct {
	// Steps: each named action's HTTP status (0: no answer).
	Steps map[string]int `json:"steps"`
	// Gets: "user path" -> status for every GET of the binary's own API
	// that takes no parameters.
	Gets map[string]int `json:"gets"`
	// Jobs: each timed job's kind -> its outcome after being run once
	// ("done", or its error with numbers blanked).
	Jobs map[string]string `json:"jobs"`
	// LogErrors: the server's log lines that name a database error
	// (SQLSTATE, a scan into Go values), numbers blanked, once each.
	LogErrors []string `json:"logErrors"`
}

// smokeConfig is what the smoke needs: the server, its database (to run
// its timed jobs now), its log, the binary's own OpenAPI document, and
// the two accounts the script made (alice an admin, bob a member, both
// with password).
type smokeConfig struct {
	URL, DB, Log, OpenAPI, Password string
}

// client is one signed-in person: cookies, the CSRF token, an app
// password for WebDAV.
type client struct {
	base, user, csrf, appPassword string
	http                          *http.Client
}

// requestTimeout bounds every request: an answer that hangs counts as
// none.
const requestTimeout = 15 * time.Second

func newClient(base, user string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{base: base, user: user, http: &http.Client{Jar: jar, Timeout: requestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// do sends one request and returns the status (0 when there was no
// answer) and the body.
func (c *client) do(method, path string, body []byte, header map[string]string) (int, []byte) {
	req, err := http.NewRequest(method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil
	}
	req.Header.Set("Origin", c.base)
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, b
}

// api sends JSON to /api/v1 and decodes the answer into out (when given
// and the call succeeded).
func (c *client) api(method, path string, in, out any) int {
	var body []byte
	if in != nil {
		body, _ = json.Marshal(in)
	}
	st, b := c.do(method, "/api/v1"+path, body, map[string]string{"Content-Type": "application/json"})
	if out != nil && st >= 200 && st < 300 {
		_ = json.Unmarshal(b, out)
	}
	return st
}

// dav sends one WebDAV request with the app password.
func (c *client) dav(method, path string, body []byte, header map[string]string) (int, []byte) {
	h := map[string]string{"Authorization": "Basic " + basic(c.user, c.appPassword)}
	for k, v := range header {
		h[k] = v
	}
	saved := c.csrf
	c.csrf = ""
	defer func() { c.csrf = saved }()
	return c.do(method, "/remote.php/dav/files/"+c.user+path, body, h)
}

func basic(user, pass string) string {
	return base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
}

// runSmoke drives the server through what people do most (sign in, files
// over WebDAV, sharing, a public link), every parameterless GET of its
// API for both accounts, and every timed job once, then reads its log.
func runSmoke(ctx context.Context, cfg smokeConfig) (smokeResult, error) {
	r := smokeResult{Steps: map[string]int{}, Gets: map[string]int{}, Jobs: map[string]string{}}
	step := func(name string, status int) { r.Steps[name] = status }

	ready := newClient(cfg.URL, "")
	st, _ := ready.do(http.MethodGet, "/readyz", nil, nil)
	step("readyz", st)

	alice, bob := newClient(cfg.URL, "alice"), newClient(cfg.URL, "bob")
	for _, c := range []*client{alice, bob} {
		var boot struct {
			CSRF string `json:"csrf"`
		}
		step("sign in "+c.user, c.api(http.MethodPost, "/auth/signin", map[string]string{"login": c.user, "password": cfg.Password}, &boot))
		c.csrf = boot.CSRF
		var pw struct {
			Secret string `json:"secret"`
		}
		step("app password "+c.user, c.api(http.MethodPost, "/me/app-passwords", map[string]string{"name": "expand-contract"}, &pw))
		c.appPassword = pw.Secret
	}

	// Files through WebDAV: a folder, an upload, a second version, a
	// listing, a download compared byte for byte, a move, a copy, a delete.
	content := []byte("expand and contract: the previous release on the new schema\n")
	st, _ = alice.dav("MKCOL", "/smoke", nil, nil)
	step("mkcol", st)
	st, _ = alice.dav(http.MethodPut, "/smoke/a.txt", content, nil)
	step("upload", st)
	st, _ = alice.dav(http.MethodPut, "/smoke/a.txt", append(content, content...), nil)
	step("upload new version", st)
	st, _ = alice.dav("PROPFIND", "/smoke", nil, map[string]string{"Depth": "1"})
	step("list", st)
	st, got := alice.dav(http.MethodGet, "/smoke/a.txt", nil, nil)
	if st == http.StatusOK && !bytes.Equal(got, append(content, content...)) {
		st = -1 // answered, but not the bytes written
	}
	step("download", st)
	dest := map[string]string{"Destination": cfg.URL + "/remote.php/dav/files/alice/smoke/b.txt"}
	st, _ = alice.dav("MOVE", "/smoke/a.txt", nil, dest)
	step("move", st)
	dest["Destination"] = cfg.URL + "/remote.php/dav/files/alice/smoke/c.txt"
	st, _ = alice.dav("COPY", "/smoke/b.txt", nil, dest)
	step("copy", st)
	st, _ = alice.dav(http.MethodDelete, "/smoke/c.txt", nil, nil)
	step("delete", st)

	// Sharing: with bob, and as a public link opened by no one signed in.
	var found struct {
		People []struct {
			ID int64 `json:"id"`
		} `json:"people"`
	}
	step("find bob", alice.api(http.MethodGet, "/shares/recipients?q=bob", nil, &found))
	if len(found.People) > 0 {
		step("share with bob", alice.api(http.MethodPost, "/shares", map[string]any{"path": "/smoke/b.txt", "type": "user", "withId": found.People[0].ID}, nil))
	} else {
		step("share with bob", -1)
	}
	var link struct {
		Token string `json:"token"`
	}
	step("share link", alice.api(http.MethodPost, "/shares", map[string]any{"path": "/smoke/b.txt", "type": "link"}, &link))
	anon := newClient(cfg.URL, "")
	step("open link", anon.api(http.MethodGet, "/public/"+url.PathEscape(link.Token), nil, nil))
	st, _ = anon.do(http.MethodGet, "/api/v1/public/"+url.PathEscape(link.Token)+"/content?download=true", nil, nil)
	step("download link", st)

	paths, err := parameterlessGets(cfg.OpenAPI)
	if err != nil {
		return r, err
	}
	for _, c := range []*client{alice, bob} {
		for _, p := range paths {
			r.Gets[c.user+" "+p] = c.api(http.MethodGet, p, nil, nil)
		}
	}

	if r.Jobs, err = runTimedJobs(ctx, cfg.DB); err != nil {
		return r, err
	}
	r.LogErrors, err = logErrors(cfg.Log)
	return r, err
}

// parameterlessGets are the GET operations of an OpenAPI document that
// take no path parameter and no required query, minus event streams
// (they never end).
func parameterlessGets(file string) ([]string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	var out []string
	for p, ops := range doc.Paths {
		raw, ok := ops["get"]
		if !ok || strings.Contains(p, "{") || bytes.Contains(raw, []byte("text/event-stream")) {
			continue
		}
		var op struct {
			Parameters []struct {
				Required bool `json:"required"`
			} `json:"parameters"`
		}
		if err := json.Unmarshal(raw, &op); err != nil {
			return nil, err
		}
		need := false
		for _, prm := range op.Parameters {
			need = need || prm.Required
		}
		if !need {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	if len(out) == 0 {
		return nil, errors.New(file + ": no GET operations without parameters")
	}
	return out, nil
}

// jobsWait bounds how long the timed jobs may take once made due.
const jobsWait = 2 * time.Minute

// runTimedJobs makes every waiting timed job (not a lane's) due now,
// wakes the runners, waits until each has run once to its end, and
// returns each kind's outcome.
func runTimedJobs(ctx context.Context, dbURL string) (map[string]string, error) {
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		return nil, err
	}
	defer conn.Close(context.Background())
	rows, err := conn.Query(ctx, `UPDATE jobs SET run_at = now() WHERE state = 'pending' AND lane = '' RETURNING id`)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		// A server that never started schedules nothing: a difference the
		// comparison reports, not an error of the smoke's.
		return map[string]string{"(any)": noJobs}, nil
	}
	if _, err := conn.Exec(ctx, "SELECT pg_notify('hearth_jobs', '')"); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(jobsWait)
	for {
		var left int
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE id = ANY($1) AND (state = 'running' OR (state = 'pending' AND attempts = 0))`, ids).Scan(&left); err != nil {
			return nil, err
		}
		if left == 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	rows, err = conn.Query(ctx, `SELECT kind, state, attempts, last_error FROM jobs WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for rows.Next() {
		var kind, state, lastErr string
		var attempts int
		if err := rows.Scan(&kind, &state, &attempts, &lastErr); err != nil {
			return nil, err
		}
		out[kind] = jobOutcome(state, attempts, lastErr)
	}
	return out, rows.Err()
}

// jobOutcome says how a timed job's run ended. The attempt is counted when
// a run starts, so one still running says nothing yet.
func jobOutcome(state string, attempts int, lastErr string) string {
	switch {
	case lastErr != "":
		return "error: " + blankNumbers(lastErr)
	case state == "done" || state != "running" && attempts > 0:
		return "done"
	default:
		return notRun
	}
}

var (
	dbError = regexp.MustCompile(`(?i)SQLSTATE|cannot scan|can't scan|number of field descriptions`)
	numbers = regexp.MustCompile(`[0-9]+`)
)

// blankNumbers makes two runs' messages comparable: ids, times and
// counts differ between them.
func blankNumbers(s string) string { return numbers.ReplaceAllString(s, "#") }

// logErrors are the server log's lines about database errors, each once:
// from a JSON line its message and error, otherwise the line.
func logErrors(file string) ([]string, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	seen := map[string]bool{}
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if !dbError.MatchString(line) {
			continue
		}
		var rec struct {
			Msg string `json:"msg"`
			Err string `json:"err"`
		}
		text := line
		if json.Unmarshal([]byte(line), &rec) == nil && rec.Msg != "" {
			text = rec.Msg + ": " + rec.Err
		}
		text = blankNumbers(text)
		if !seen[text] {
			seen[text] = true
			out = append(out, text)
		}
	}
	sort.Strings(out)
	return out, sc.Err()
}

// The two outcomes of a run that say nothing of a timed job: none was
// tried, or not to its end.
const (
	noJobs = "no timed job was waiting"
	notRun = "did not finish in time" // jobsWait
)

// compareSmoke reports what the run on the new schema did worse than the
// baseline. A step that failed in the baseline means the smoke itself no
// longer fits the previous release, and so does a timed job that did not
// run there: both are reported, so the smoke is fixed rather than
// silently testing less.
func compareSmoke(base, cand smokeResult) []string {
	var out []string
	for _, name := range sortedKeys(base.Steps) {
		b, c := base.Steps[name], cand.Steps[name]
		if b < 200 || b >= 400 {
			out = append(out, fmt.Sprintf("step %q fails on the previous release's own schema too (%d): the smoke needs fixing", name, b))
		} else if c != b {
			out = append(out, fmt.Sprintf("step %q: %d on the previous release's schema, %d on the new one", name, b, c))
		}
	}
	for _, name := range sortedKeys(base.Gets) {
		b, c := base.Gets[name], cand.Gets[name]
		if b != c && (c == 0 || c >= 500 || (b < 400 && c >= 400)) {
			out = append(out, fmt.Sprintf("GET %s: %d on the previous release's schema, %d on the new one", name, b, c))
		}
	}
	for _, kind := range sortedKeys(base.Jobs) {
		if r := base.Jobs[kind]; r == noJobs || r == notRun {
			out = append(out, fmt.Sprintf("job %s on the previous release's own schema: %s: the smoke needs fixing", kind, r))
		}
	}
	for _, kind := range sortedKeys(cand.Jobs) {
		if c := cand.Jobs[kind]; c != "done" && c != base.Jobs[kind] {
			out = append(out, fmt.Sprintf("job %s: %q on the previous release's schema, %q on the new one", kind, base.Jobs[kind], c))
		}
	}
	for _, kind := range sortedKeys(base.Jobs) {
		if _, ok := cand.Jobs[kind]; !ok {
			out = append(out, fmt.Sprintf("job %s ran on the previous release's schema and was not scheduled on the new one", kind))
		}
	}
	was := map[string]bool{}
	for _, l := range base.LogErrors {
		was[l] = true
	}
	for _, l := range cand.LogErrors {
		if !was[l] {
			out = append(out, "log: "+l)
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
