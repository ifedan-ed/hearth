package load

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"hearth/scripts/copilot-eval/corpus"
)

// Settings is what the loader needs.
type Settings struct {
	// Base is the Hearth under test (http://localhost:PORT).
	Base string
	// AdminLogin and AdminPassword: an admin of that Hearth.
	AdminLogin, AdminPassword string
	// Password is given to both test accounts.
	Password string
	// IMAP is the test mailbox server (host:port, no TLS), whose
	// accounts sign in with the password "pass" (scripts/mailtest).
	IMAP string
	// Log prints progress.
	Log func(format string, args ...any)
}

// Accounts are the user names made.
const (
	AdaUser = "evalada"
	BenUser = "evalben"
	// AdaMail is Ada's test mailbox.
	AdaMail = "ada.marsh@larkfield.test"
)

// Load puts the whole corpus in. It refuses anything but localhost.
func Load(s Settings, c *corpus.Corpus) error {
	u, err := url.Parse(s.Base)
	if err != nil || (u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1") {
		return fmt.Errorf("load: %q is not localhost; the corpus goes into test servers only", s.Base)
	}
	admin, err := SignIn(s.Base, s.AdminLogin, s.AdminPassword)
	if err != nil {
		return err
	}
	ada, err := account(admin, s, AdaUser, "Ada Marsh", AdaMail)
	if err != nil {
		return err
	}
	ben, err := account(admin, s, BenUser, "Ben Okafor", "ben.okafor@larkfield.test")
	if err != nil {
		return err
	}
	libs, err := teamFolders(ada, ben)
	if err != nil {
		return err
	}
	s.Log("accounts, teams and team folders made")

	byOwner := map[string][]*corpus.Doc{}
	for _, d := range c.Docs {
		byOwner[d.Owner] = append(byOwner[d.Owner], d)
	}
	// Files, by the person who puts them there: Ada her own and the
	// Finance folder's, Ben his own and the Executive folder's.
	for _, job := range []struct {
		who   *Client
		owner string
		lib   string
	}{{ada, corpus.Ada, ""}, {ada, corpus.TeamFinance, libs["Finance"]}, {ben, corpus.Ben, ""}, {ben, corpus.TeamExecutive, libs["Executive"]}} {
		n, err := upload(job.who, job.lib, byOwner[job.owner])
		if err != nil {
			return err
		}
		s.Log("%s: %d files", job.owner, n)
	}
	if err := unshared(ben, ada, byOwner[corpus.Ben]); err != nil {
		return err
	}
	for _, nb := range corpus.Notebooks {
		if _, err := ada.Do("POST", "/api/v1/notes/import?kind=markdown&name="+q(nb), "application/zip", bytes.NewReader(corpus.NotesZip(c.Docs, nb))); err != nil {
			return err
		}
	}
	s.Log("notes imported")
	// A slice has no mail (CI has no test mailbox).
	hasMail := slices.ContainsFunc(byOwner[corpus.Ada], func(d *corpus.Doc) bool { return d.Kind == "mail" })
	switch {
	case hasMail && s.IMAP == "":
		return fmt.Errorf("load: the corpus has mail but no test mailbox server was given")
	case hasMail:
		if err := mailbox(ada, s.IMAP, byOwner[corpus.Ada]); err != nil {
			return err
		}
		s.Log("mail appended and the mailbox connected")
	}
	if err := pim(ada, c.Docs); err != nil {
		return err
	}
	s.Log("events, contacts and tasks in")
	if err := sitesOf(ada, ben, byOwner); err != nil {
		return err
	}
	s.Log("sites made")
	return nil
}

// account makes a person (the admin) and signs them in.
func account(admin *Client, s Settings, user, name, email string) (*Client, error) {
	err := admin.JSON("POST", "/api/v1/admin/users", map[string]any{"username": user, "displayName": name, "email": email, "password": s.Password}, nil)
	if err != nil {
		return nil, err
	}
	return SignIn(s.Base, user, s.Password)
}

// teamFolders: the Finance team (Ada and Ben) and the Executive team
// (Ben alone), each with its space's library (team folders became
// spaces' libraries on 2026-11-28): the address each team's files go to,
// by team name ("/api/v1/spaces/ID/libraries/LIB").
func teamFolders(ada, ben *Client) (map[string]string, error) {
	out := map[string]string{}
	for _, t := range []struct {
		name    string
		members []*Client
	}{{"Finance", []*Client{ada, ben}}, {"Executive", []*Client{ben}}} {
		var team struct {
			Team struct {
				ID int64 `json:"id"`
			} `json:"team"`
		}
		// The team's maker is its owner; Ben makes both, then adds Ada
		// to Finance.
		if err := ben.JSON("POST", "/api/v1/teams", map[string]string{"name": t.name}, &team); err != nil {
			return nil, err
		}
		for _, m := range t.members {
			if m == ben {
				continue
			}
			if err := ben.JSON("PUT", fmt.Sprintf("/api/v1/teams/%d/members/%d", team.Team.ID, m.ID), map[string]string{"role": "member"}, nil); err != nil {
				return nil, err
			}
		}
		var space struct {
			ID int64 `json:"id"`
		}
		if err := ben.JSON("GET", fmt.Sprintf("/api/v1/space-of-team/%d", team.Team.ID), nil, &space); err != nil {
			return nil, err
		}
		var contents struct {
			Libraries []struct {
				ID int64 `json:"id"`
			} `json:"libraries"`
		}
		if err := ben.JSON("GET", fmt.Sprintf("/api/v1/spaces/%d/contents", space.ID), nil, &contents); err != nil {
			return nil, err
		}
		if len(contents.Libraries) == 0 {
			return nil, fmt.Errorf("load: the %s space has no library", t.name)
		}
		out[t.name] = fmt.Sprintf("/api/v1/spaces/%d/libraries/%d", space.ID, contents.Libraries[0].ID)
	}
	return out, nil
}

// upload puts files in, making their folders first, eight at a time:
// the person's own files, or a space's library (lib: its API address).
func upload(c *Client, lib string, docs []*corpus.Doc) (int, error) {
	dirs := map[string]bool{}
	var files []*corpus.Doc
	for _, d := range docs {
		if d.Kind != "file" {
			continue
		}
		files = append(files, d)
		for dir := path.Dir(path.Join("/", d.Path)); dir != "/"; dir = path.Dir(dir) {
			dirs[dir] = true
		}
	}
	var list []string
	for d := range dirs {
		list = append(list, d)
	}
	sort.Strings(list) // parents before children
	mkdir, put := "/api/v1/files/folder", "/api/v1/files/content"
	if lib != "" {
		mkdir, put = lib+"/folders", lib+"/content"
	}
	for _, d := range list {
		_, err := c.Do("POST", mkdir, "application/json", strings.NewReader(fmt.Sprintf(`{"path":%q}`, d)))
		var e *Error
		if err != nil && !(errors.As(err, &e) && e.Status == 409) {
			return 0, err
		}
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	slots := make(chan struct{}, 8)
	for _, d := range files {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			p := path.Join("/", d.Path)
			if _, err := c.Do("PUT", put+"?path="+q(p), "application/octet-stream", bytes.NewReader(d.Bytes())); err != nil {
				mu.Lock()
				first = errors.Join(first, err)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return len(files), first
}

// unshared: Ben shares the files marked so with Ada, then stops, as
// happens when a share was a mistake. Ada must find nothing of them.
func unshared(ben, ada *Client, docs []*corpus.Doc) error {
	for _, d := range docs {
		if d.Fields["shared"] != "removed" {
			continue
		}
		var sh struct {
			ID int64 `json:"id"`
		}
		if err := ben.JSON("POST", "/api/v1/shares", map[string]any{"path": d.Path, "type": "user", "withId": ada.ID, "permissions": 1}, &sh); err != nil {
			return err
		}
		if sh.ID == 0 {
			return fmt.Errorf("load: no share id for %s", d.Path)
		}
		if _, err := ben.Do("DELETE", fmt.Sprintf("/api/v1/shares/%d", sh.ID), "", nil); err != nil {
			return err
		}
	}
	return nil
}

// IndexState is the content index's state as the admin view gives it.
type IndexState struct {
	Ready, Waiting, Skipped, Failed, Queued, Backfilling, Parts, WithVectors int
}

// WaitIndex waits until the content index has read everything loaded
// (nothing queued, every storage past its first pass) and returns its
// state, so arms 2 to 5 are asked of a finished index. While it waits,
// busy (if given) is sampled.
func WaitIndex(s Settings, timeout time.Duration, busy *Sampler) (IndexState, error) {
	admin, err := SignIn(s.Base, s.AdminLogin, s.AdminPassword)
	if err != nil {
		return IndexState{}, err
	}
	// The changes' nudge waits two seconds before its job is queued.
	time.Sleep(3 * time.Second)
	deadline := time.Now().Add(timeout)
	calm := 0
	for {
		if busy != nil {
			if err := busy.Sample(); err != nil {
				return IndexState{}, err
			}
		}
		var st struct {
			Ready, Waiting, Skipped, Failed, Queued, Backfilling, Parts, WithVectors int
		}
		if err := admin.JSON("GET", "/api/v1/admin/index", nil, &st); err != nil {
			return IndexState{}, err
		}
		out := IndexState(st)
		if st.Queued == 0 && st.Backfilling == 0 {
			if calm++; calm == 2 {
				return out, nil
			}
		} else {
			calm = 0
		}
		if time.Now().After(deadline) {
			return out, fmt.Errorf("the index has not finished after %v: %+v", timeout, out)
		}
		time.Sleep(2 * time.Second)
	}
}
