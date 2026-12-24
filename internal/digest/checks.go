package digest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/netguard"
	"hearth/internal/procfs"
	"hearth/internal/quota"
	"hearth/internal/stats"
)

// The attention checks. Each one measures now, when the mail is made, and
// lists only what it found wrong; a check that could not look says so in
// the System section instead of raising a problem it has not seen. A
// healthy Hearth gets no attention items at all.

// Thresholds. Fixed, and named in docs/features.md ("Weekly summary for admins"), rather than settings: they
// decide what counts as a problem, which should not drift per server.
const (
	// NearQuota is the share of a quota at which a storage is listed.
	NearQuota = 0.9
	// DiskFree is the share of the file store's disk that must stay free.
	DiskFree = 0.1
	// ErrorLines is how many ERROR lines in a week are worth a look.
	ErrorLines = 25
	// RetryingAttempts: a job waiting after this many failed attempts.
	RetryingAttempts = 3
	// certWarn is the most warning a certificate gets: Caddy and other
	// ACME clients renew with a third of the lifetime left (30 days of a
	// 90-day certificate), so one this close has failed to renew.
	certWarn = 14 * 24 * time.Hour
)

// Item is one thing that needs the admins' attention.
type Item struct {
	Title  string
	Detail string
	// Link is the admin page (a path) where it is dealt with, or "".
	Link string
}

// Engine is a service Hearth relies on, checked by Check. Check answers
// ErrNotInUse when the engine is not set up, which is not a problem.
type Engine struct {
	Name  string
	Link  string
	Check func(ctx context.Context) error
}

// ErrNotInUse: the engine is not set up or switched off.
var ErrNotInUse = errors.New("not in use")

// CertTarget is a host whose certificate is checked, and the address to
// reach it at (host:443 unless a test says otherwise).
type CertTarget struct {
	Host, Addr string
}

// Checks are how the attention checks reach outside the database.
type Checks struct {
	// Engines are the configured engines (Office, which also converts
	// office files to PDF, the virus scanner, LiteLLM, Qdrant,
	// Vaultwarden).
	Engines []Engine
	// CertTargets lists the hosts whose certificates are checked:
	// Hearth's own and the Office engine's public address.
	CertTargets func(ctx context.Context) []CertTarget
	// Roots verifies certificates (nil: the system's).
	Roots *x509.CertPool
	// StorageDir is the local file store, whose disk must not fill; ""
	// for S3, which has no disk of Hearth's to fill.
	StorageDir string
	// Statfs reads a disk's size and free space (procfs.ReadDisk).
	Statfs func(dir string) (total, free uint64, err error)
	// RetryAfter is the wait before an engine that did not answer is
	// asked again; only twice silent counts (default 15 s).
	RetryAfter time.Duration
	// Timeout bounds each probe (default 10 s).
	Timeout time.Duration
}

func (c *Checks) defaults() {
	if c.RetryAfter == 0 {
		c.RetryAfter = 15 * time.Second
	}
	if c.Timeout == 0 {
		c.Timeout = 10 * time.Second
	}
	if c.Statfs == nil {
		c.Statfs = procfs.ReadDisk
	}
}

// attention runs every check. notes are what could not be checked.
func (s *Service) attention(ctx context.Context, since, until time.Time) (items []Item, notes []string, err error) {
	// The network checks run alongside the database ones: an engine that
	// does not answer costs RetryAfter, once.
	var wg sync.WaitGroup
	var engineItems, certItems []Item
	var certNotes []string
	wg.Add(2)
	go func() { defer wg.Done(); engineItems = s.checkEngines(ctx) }()
	go func() { defer wg.Done(); certItems, certNotes = s.checkCerts(ctx) }()

	jobItems, jerr := s.checkJobs(ctx, since, until)
	virus, verr := s.checkVirus(ctx, since, until)
	quotaItems, qerr := s.checkQuota(ctx)
	disk, dnote := s.checkDisk()
	errs, eerr := s.checkErrors(ctx, since, until)
	wg.Wait()
	if err = errors.Join(jerr, verr, qerr, eerr); err != nil {
		return nil, nil, err
	}
	for _, l := range [][]Item{certItems, engineItems, jobItems, virus, quotaItems, disk, errs} {
		items = append(items, l...)
	}
	notes = append(certNotes, dnote...)
	return items, notes, nil
}

// checkCerts lists certificates that are invalid or close to expiry.
func (s *Service) checkCerts(ctx context.Context) ([]Item, []string) {
	if s.d.Checks.CertTargets == nil {
		return nil, nil
	}
	var items []Item
	var notes []string
	for _, t := range s.d.Checks.CertTargets(ctx) {
		it, note := s.checkCert(ctx, t)
		if it != nil {
			items = append(items, *it)
		}
		if note != "" {
			notes = append(notes, note)
		}
	}
	return items, notes
}

// checkCert connects to one host as a browser would and reads the
// certificate it is served. Not reaching the host at all is a note, not an
// item: from inside a container that may be the network, not the
// certificate.
func (s *Service) checkCert(ctx context.Context, t CertTarget) (*Item, string) {
	ctx, cancel := context.WithTimeout(ctx, s.d.Checks.Timeout)
	defer cancel()
	d := tls.Dialer{NetDialer: netguard.Dialer(0), Config: &tls.Config{ServerName: t.Host, RootCAs: s.d.Checks.Roots, MinVersion: tls.VersionTLS12}}
	conn, err := d.DialContext(ctx, "tcp", t.Addr)
	if err != nil {
		var verr *tls.CertificateVerificationError
		if errors.As(err, &verr) {
			return &Item{Title: "The certificate of " + t.Host + " is not valid", Detail: certReason(verr.Err)}, ""
		}
		return nil, "The certificate of " + t.Host + " was not checked: " + firstLine(err.Error())
	}
	defer conn.Close()
	leaf := conn.(*tls.Conn).ConnectionState().PeerCertificates[0]
	left := leaf.NotAfter.Sub(s.d.Now())
	warn := min(certWarn, leaf.NotAfter.Sub(leaf.NotBefore)/4)
	if left < warn {
		return &Item{Title: "The certificate of " + t.Host + " expires soon",
			Detail: fmt.Sprintf("It expires on %s, in %s, and has not been renewed.", leaf.NotAfter.UTC().Format("2 January 2006 15:04 MST"), days(left))}, ""
	}
	return nil, ""
}

// certReason says why a certificate was refused, in words.
func certReason(err error) string {
	var inv x509.CertificateInvalidError
	var host x509.HostnameError
	var auth x509.UnknownAuthorityError
	switch {
	case errors.As(err, &inv) && inv.Reason == x509.Expired:
		return "It has expired: " + firstLine(inv.Detail)
	case errors.As(err, &host):
		return "It does not cover this name."
	case errors.As(err, &auth):
		return "It is not signed by an authority browsers trust."
	}
	return firstLine(err.Error())
}

// checkEngines asks every configured engine, and again after RetryAfter
// for those that did not answer: one dropped request is not an outage.
func (s *Service) checkEngines(ctx context.Context) []Item {
	type result struct {
		e   Engine
		err error
	}
	res := make([]result, len(s.d.Checks.Engines))
	var wg sync.WaitGroup
	for i, e := range s.d.Checks.Engines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := s.probe(ctx, e)
			if err != nil && !errors.Is(err, ErrNotInUse) {
				select {
				case <-time.After(s.d.Checks.RetryAfter):
					err = s.probe(ctx, e)
				case <-ctx.Done():
					err = ctx.Err()
				}
			}
			res[i] = result{e, err}
		}()
	}
	wg.Wait()
	var items []Item
	for _, r := range res {
		if r.err != nil && !errors.Is(r.err, ErrNotInUse) {
			items = append(items, Item{Title: r.e.Name + " does not answer", Link: r.e.Link,
				Detail: fmt.Sprintf("Asked twice, %s apart: %s", spoken(s.d.Checks.RetryAfter), firstLine(r.err.Error()))})
		}
	}
	return items
}

func (s *Service) probe(ctx context.Context, e Engine) error {
	ctx, cancel := context.WithTimeout(ctx, s.d.Checks.Timeout)
	defer cancel()
	return e.Check(ctx)
}

// HTTPCheck is an engine check that GETs url and wants a 2xx answer.
func HTTPCheck(client *http.Client, rawURL string) func(context.Context) error {
	if client == nil {
		client = http.DefaultClient
	}
	return func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			// The URL's error repeats the address; the cause is enough.
			var ue *url.Error
			if errors.As(err, &ue) {
				return ue.Err
			}
			return err
		}
		resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			return fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return nil
	}
}

// checkJobs lists jobs that failed for good this week (one-off kinds),
// recurring kinds whose latest run failed, and jobs stuck retrying.
func (s *Service) checkJobs(ctx context.Context, since, until time.Time) ([]Item, error) {
	q := store.New(s.d.Pool)
	failed, err := q.DigestFailedJobs(ctx, store.DigestFailedJobsParams{Since: &since, Until: &until})
	if err != nil {
		return nil, err
	}
	recurring, err := q.DigestRecurringFailing(ctx)
	if err != nil {
		return nil, err
	}
	retrying, err := q.DigestRetryingJobs(ctx, RetryingAttempts)
	if err != nil {
		return nil, err
	}
	var items []Item
	for _, r := range recurring {
		items = append(items, Item{Title: "Scheduled job " + r.Kind + " is failing", Link: "/admin/jobs",
			Detail: "Its last run, " + r.FinishedAt.UTC().Format("2 January 15:04 MST") + ", failed: " + firstLine(r.LastError)})
	}
	for _, r := range failed {
		items = append(items, Item{Title: fmt.Sprintf("%s of job %s failed", count(r.N, "run", "runs"), r.Kind), Link: "/admin/jobs",
			Detail: "The latest error: " + firstLine(r.LastError)})
	}
	for _, r := range retrying {
		items = append(items, Item{Title: fmt.Sprintf("%s of job %s keep failing", count(r.N, "run", "runs"), r.Kind), Link: "/admin/jobs",
			Detail: fmt.Sprintf("Waiting for attempt %d: %s", r.Attempts+1, firstLine(r.LastError))})
	}
	return items, nil
}

// checkVirus lists uploads the virus scan refused this week.
func (s *Service) checkVirus(ctx context.Context, since, until time.Time) ([]Item, error) {
	rows, err := store.New(s.d.Pool).DigestVirusFound(ctx, store.DigestVirusFoundParams{Since: since, Until: until})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	var n int64
	var parts []string
	for _, r := range rows {
		n += r.N
		who := r.ActorName
		if who == "" {
			who = "a link's visitor"
		}
		parts = append(parts, fmt.Sprintf("%s from %s (%d)", r.Virus, who, r.N))
	}
	return []Item{{Title: fmt.Sprintf("The virus scan refused %s", count(n, "upload", "uploads")), Link: "/admin/audit",
		Detail: strings.Join(parts, "; ")}}, nil
}

// checkQuota lists personal storages and spaces' libraries at NearQuota
// or more of their quota. A person's quota is their effective one
// (internal/quota: own, a group's or the default), read for everyone
// with files in one statement.
func (s *Service) checkQuota(ctx context.Context) ([]Item, error) {
	q := store.New(s.d.Pool)
	homes, err := q.DigestHomeUse(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(homes))
	for i, h := range homes {
		ids[i] = h.ID
	}
	inputs, err := quota.Read(ctx, q, ids...)
	if err != nil {
		return nil, err
	}
	type near struct {
		name        string
		used, limit int64
	}
	var people []near
	for _, h := range homes {
		limit := quota.Resolve(inputs[h.ID]).Limit
		if limit > 0 && float64(h.Used) >= float64(limit)*NearQuota {
			people = append(people, near{h.Username, h.Used, limit})
		}
	}
	// Fullest first, as the libraries below.
	sort.Slice(people, func(i, j int) bool {
		a, b := float64(people[i].used)/float64(people[i].limit), float64(people[j].used)/float64(people[j].limit)
		if a != b {
			return a > b
		}
		return people[i].name < people[j].name
	})
	folders, err := q.DigestNearQuotaFolders(ctx, NearQuota)
	if err != nil {
		return nil, err
	}
	var items []Item
	for _, u := range people {
		items = append(items, Item{Title: u.name + "'s storage is " + percent(u.used, u.limit) + " full", Link: "/admin/users",
			Detail: Bytes(u.used) + " of " + Bytes(u.limit) + "."})
	}
	for _, f := range folders {
		items = append(items, Item{Title: "The space " + f.Name + " is " + percent(f.Used, f.Quota) + " full", Link: "/admin/spaces",
			Detail: Bytes(f.Used) + " of " + Bytes(f.Quota) + "."})
	}
	return items, nil
}

// checkDisk lists the file store's disk when less than DiskFree of it is
// free.
func (s *Service) checkDisk() ([]Item, []string) {
	if s.d.Checks.StorageDir == "" {
		return nil, nil
	}
	total, free, err := s.d.Checks.Statfs(s.d.Checks.StorageDir)
	if err != nil {
		return nil, []string{"The file store's free space was not checked: " + firstLine(err.Error())}
	}
	if total == 0 || float64(free) >= DiskFree*float64(total) {
		return nil, nil
	}
	return []Item{{Title: "The file store's disk is " + percent(int64(total-free), int64(total)) + " full",
		Detail: Bytes(int64(free)) + " free of " + Bytes(int64(total)) + "."}}, nil
}

// checkErrors lists the week's ERROR lines when there are ErrorLines or
// more, with the most frequent messages.
func (s *Service) checkErrors(ctx context.Context, since, until time.Time) ([]Item, error) {
	rows, err := store.New(s.d.Pool).StatsErrors(ctx, store.StatsErrorsParams{Since: stats.Day(since), Until: stats.Day(until)})
	if err != nil {
		return nil, err
	}
	var n int64
	for _, r := range rows {
		n += r.N
	}
	if n < ErrorLines {
		return nil, nil
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].N > rows[j].N })
	var top []string
	for _, r := range rows[:min(3, len(rows))] {
		top = append(top, fmt.Sprintf("%q %d times", r.Msg, r.N))
	}
	return []Item{{Title: fmt.Sprintf("%d errors were logged this week", n), Detail: "Most often: " + strings.Join(top, ", ") + "."}}, nil
}

// --------------------------------------------------------------- words --

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

func count(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return Num(n) + " " + many
}

// spoken writes a short wait as people read it: "15 s", "250 ms".
func spoken(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%d ms", d.Milliseconds())
	}
	return fmt.Sprintf("%g s", d.Seconds())
}

func days(d time.Duration) string {
	if d < 0 {
		return "the past"
	}
	if d < 48*time.Hour {
		return count(int64(d/time.Hour), "hour", "hours")
	}
	return count(int64(d/(24*time.Hour)), "day", "days")
}

func percent(used, of int64) string {
	if of <= 0 {
		return "0%"
	}
	return fmt.Sprintf("%d%%", used*100/of)
}

// hostOf is a URL's host name, or "" when it is not https (no
// certificate to check).
func hostOf(raw string) (host, addr string) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return "", ""
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return u.Hostname(), net.JoinHostPort(u.Hostname(), port)
}

// CertTargetsOf turns public addresses into the certificate checks for
// them, each host once; plain http ones are left out.
func CertTargetsOf(urls ...string) []CertTarget {
	var out []CertTarget
	seen := map[string]bool{}
	for _, u := range urls {
		h, a := hostOf(u)
		if h == "" || seen[a] {
			continue
		}
		seen[a] = true
		out = append(out, CertTarget{Host: h, Addr: a})
	}
	return out
}
