package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"hearth/internal/sealstream"
	"hearth/internal/talk"
)

// play is the servers and the people of a run: Dan at harbor, Ana at
// cedar, Cy at birch. Birch sorts first, so that it is told before cedar
// where a chat has both.
type play struct {
	harbor, cedar, birch *server
	dan, ana, cy         *person
	chatDan, chatAna     int64 // the chat Dan started with Ana, on each side
	groupDan, groupAna   int64
	groupCy              int64
	notes                []string
}

func (p *play) note(format string, a ...any) { p.notes = append(p.notes, fmt.Sprintf(format, a...)) }

// step is one thing that has to hold. need: without it the rest makes no
// sense.
type step struct {
	name string
	need bool
	run  func(*play) error
}

func main() {
	dir := flag.String("dir", "", "an empty folder for the servers")
	bin := flag.String("bin", "", "the folder with this tree's hearth")
	old := flag.String("old", "", "the folder with an earlier one: cedar and birch start with it, and cedar is upgraded in the middle")
	livekit := flag.String("livekit", "", "deploy/livekit, for a LiveKit for each server and calls from browsers: the program then needs the web app in it")
	hold := flag.Bool("hold", false, "only start the servers, say on one line how to reach them, and take them away once standard input ends")
	flag.Parse()
	b, err := newBed(*dir, *livekit)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fedbed:", err)
		os.Exit(1)
	}
	var failed int
	if *hold {
		failed = held(b, *bin)
	} else {
		failed = run(b, *bin, *old)
	}
	b.close()
	if failed > 0 {
		os.Exit(1)
	}
}

// held keeps the servers for a browser test, with somebody on each whose
// browser has not been there yet.
func held(b *bed, bin string) (failed int) {
	type reached struct {
		Host  string `json:"host"`
		Port  string `json:"port"`
		App   string `json:"app"`
		Caddy string `json:"caddy"`
	}
	said := struct {
		Password string             `json:"password"`
		Servers  map[string]reached `json:"servers"`
	}{password, map[string]reached{}}
	for _, who := range [][3]string{{"harbor", "ben", "Ben Okafor"}, {"cedar", "ivy", "Ivy Marsh"}, {"birch", "kai", "Kai Lindqvist"}} {
		s, err := b.add(who[0], bin)
		if err == nil {
			err = s.account(who[1], who[2])
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "fedbed:", err)
			return 1
		}
		said.Servers[s.name] = reached{s.host, s.port, s.c("app"), s.c("caddy")}
	}
	line, _ := json.Marshal(said)
	fmt.Println("READY", string(line))
	_, _ = io.Copy(io.Discard, os.Stdin)
	return 0
}

func run(b *bed, bin, old string) (failed int) {
	p, steps := &play{}, steps
	other := bin
	if old != "" {
		other, steps = old, append(slices.Clone(first), upgraded(bin)...)
	}
	start := time.Now()
	if err := p.open(b, bin, other); err != nil {
		fmt.Println("FAIL  the servers start:", err)
		return 1
	}
	fmt.Printf("three servers up after %v\n", time.Since(start).Round(time.Second))
	for _, s := range steps {
		p.notes = nil
		at := time.Now()
		err := s.run(p)
		word := "ok   "
		if err != nil {
			word, failed = "FAIL ", failed+1
		}
		fmt.Printf("%s %s (%v)\n", word, s.name, time.Since(at).Round(100*time.Millisecond))
		for _, n := range p.notes {
			fmt.Println("        ", n)
		}
		if err != nil {
			fmt.Println("        ", err)
			if s.need {
				return failed
			}
		}
	}
	return failed
}

func (p *play) open(b *bed, bin, other string) (err error) {
	if p.harbor, err = b.add("harbor", bin); err != nil {
		return err
	}
	if p.cedar, err = b.add("cedar", other); err != nil {
		return err
	}
	if p.birch, err = b.add("birch", other); err != nil {
		return err
	}
	if p.dan, err = p.harbor.person("dan", "Dan Reyes", "--admin"); err != nil {
		return err
	}
	if p.ana, err = p.cedar.person("ana", "Ana Sousa", "--admin"); err != nil {
		return err
	}
	p.cy, err = p.birch.person("cy", "Cy Lund", "--admin")
	return err
}

// first are the steps for any two versions.
var first = []step{
	{"found by name on a connected server", false, connected},
	{"a folder shared, read, written in and taken back", false, folder},
	{"a chat asked for, accepted, written in from both sides", true, chat},
	{"a group of three servers", true, group},
}

var steps = append(slices.Clone(first), []step{
	{"an invitation accepted", false, invitation},
	{"a big file and a folder of many files, through a share", false, bigFiles},
	{"the follower away: 250 messages wait and arrive", false, followerAway},
	{"the chat's own server away: refused fast, nothing else is slowed", false, hostAway},
	{"one server of a group hangs: the other gets its messages", false, hanging},
	{"files in a group of three servers, its own server away", false, chatFiles},
	{"messages expire on all three, one of them away meanwhile", false, expiry},
	{"a share taken back while the other server is away", false, withdrawnAway},
	{"a share accepted while its own server is away", false, acceptedAway},
	{"a server whose clock is wrong", false, wrongClock},
	{"the follower restored from a backup", false, followerRestored},
	{"the chat's own server restored from a backup", false, hostRestored},
	{"an Encrypted chat, its own server restored to before its last key", false, sealedRestored},
	{"an account removed, and its name given to somebody else", false, removed},
	{"a server with a new key", false, newKey},
	{"away for days, with messages of 60 groups waiting", false, manyWaiting},
}...)

// upgraded are the steps once the older servers were seen to work.
func upgraded(bin string) []step {
	return []step{
		{"an Encrypted chat, its own server restored to before its last key", false, sealedRestored},
		{"messages are not set to expire with an older server in the chat", false, func(p *play) error {
			a, err := p.dan.do("PUT", "/talk/rooms/"+itoa(p.groupDan)+"/expiry", map[string]any{"seconds": 3600})
			if err == nil && a.status == 204 {
				p.note("the older servers know messages that expire")
				return nil
			}
			if err == nil && a.code() != "talk_expires" {
				err = fmt.Errorf("%d %s", a.status, a.raw)
			}
			return err
		}},
		{"cedar upgraded in the middle: the chat and the group go on", false, func(p *play) error {
			if err := p.cedar.stop(); err != nil {
				return err
			}
			if err := p.dan.say(p.chatDan, "Written during the upgrade"); err != nil {
				return err
			}
			p.cedar.bin = bin
			if err := errors.Join(p.cedar.up(), p.cedar.signinAll()); err != nil {
				return err
			}
			if _, err := p.ana.has(p.chatAna, "Written during the upgrade", 3*time.Minute); err != nil {
				return err
			}
			if err := p.ana.say(p.groupAna, "From the new version"); err != nil {
				return err
			}
			if _, err := p.dan.has(p.groupDan, "From the new version", time.Minute); err != nil {
				return err
			}
			_, err := p.cy.has(p.groupCy, "From the new version", time.Minute)
			return err
		}},
		{"the third upgraded too: an invitation accepted", false, func(p *play) error {
			p.birch.bin = bin
			if err := errors.Join(p.birch.stop(), p.birch.up(), p.birch.signinAll()); err != nil {
				return err
			}
			return invitation(p)
		}},
	}
}

func connected(p *play) error {
	for _, c := range []struct {
		p  *person
		to *server
	}{{p.dan, p.cedar}, {p.ana, p.harbor}} {
		if _, err := c.p.call(201, "POST", "/admin/connected-servers", map[string]any{"address": c.to.host}); err != nil {
			return err
		}
	}
	a, err := p.dan.call(200, "GET", "/shares/recipients/elsewhere?q=sousa", nil)
	if err == nil && (len(a.list("people")) != 1 || a.list("people")[0]["address"] != p.ana.at()) {
		err = fmt.Errorf("found: %s", a.raw)
	}
	return err
}

// share has Dan share something with Ana, and gives the share's number.
func (p *play) share(path string, permissions int) (int64, error) {
	a, err := p.dan.call(201, "POST", "/shares", map[string]any{"path": path, "type": "remote", "with": p.ana.at(), "permissions": permissions})
	return a.id(), err
}

// offered is a share offered to Ana, by its name.
func (p *play) offered(name string) (map[string]any, error) {
	a, err := p.ana.call(200, "GET", "/shares/remote", nil)
	if err != nil {
		return nil, err
	}
	for _, s := range a.list("shares") {
		if s["name"] == name {
			return s, nil
		}
	}
	return nil, nil
}

func (p *play) accept(name string) error {
	s, err := p.offered(name)
	if err != nil || s == nil {
		return errors.Join(err, fmt.Errorf("%s is not offered", name))
	}
	_, err = p.ana.call(204, "POST", "/shares/remote/"+itoa(int64(s["id"].(float64)))+"/accept", nil)
	return err
}

func (p *person) put(path, text string) error {
	_, err := p.call(200, "PUT", "/files/content?path="+q(path), text)
	return err
}

func (p *person) reads(path, text string) error {
	a, err := p.call(200, "GET", "/files/content?path="+q(path), nil)
	if err == nil && a.raw != text {
		err = fmt.Errorf("%s reads %.80q in %s", p.at(), a.raw, path)
	}
	return err
}

func (p *person) folder(path string) error {
	_, err := p.call(201, "POST", "/files/folder", map[string]any{"path": path})
	return err
}

func folder(p *play) error {
	if err := errors.Join(p.dan.folder("/Trip"), p.dan.put("/Trip/plan.txt", "by train")); err != nil {
		return err
	}
	id, err := p.share("/Trip", 15)
	if err != nil {
		return err
	}
	if err := p.accept("Trip"); err != nil {
		return err
	}
	if err := errors.Join(p.ana.reads("/Trip/plan.txt", "by train"), p.ana.put("/Trip/list.txt", "boots"), p.ana.put("/Trip/plan.txt", "by boat")); err != nil {
		return err
	}
	if err := errors.Join(p.dan.reads("/Trip/list.txt", "boots"), p.dan.reads("/Trip/plan.txt", "by boat")); err != nil {
		return err
	}
	if _, err := p.dan.call(204, "DELETE", "/shares/"+itoa(id), nil); err != nil {
		return err
	}
	return within(20*time.Second, "gone at Ana's", func() bool { s, err := p.offered("Trip"); return err == nil && s == nil })
}

// expiry has the group's messages go after an hour. An hour passes by
// moving the times in each database; each server's own sweep, once a
// minute, does the rest.
func expiry(p *play) error {
	at := "/talk/rooms/" + itoa(p.groupDan) + "/expiry"
	if _, err := p.dan.call(204, "PUT", at, map[string]any{"seconds": 3600}); err != nil {
		return err
	}
	if err := errors.Join(p.ana.say(p.groupAna, "Gone in an hour, from cedar"), p.dan.say(p.groupDan, "Gone in an hour, from harbor")); err != nil {
		return err
	}
	for who, room := range map[*person]int64{p.ana: p.groupAna, p.cy: p.groupCy} {
		if _, err := who.has(room, "Gone in an hour, from harbor", time.Minute); err != nil {
			return err
		}
	}
	if err := p.birch.stop(); err != nil {
		return err
	}
	if err := p.dan.say(p.groupDan, "Birch never has this"); err != nil {
		return err
	}
	if _, err := p.ana.has(p.groupAna, "Birch never has this", time.Minute); err != nil {
		return err
	}
	hour := func(servers ...*server) error {
		var errs []error
		for _, s := range servers {
			_, err := s.sql("UPDATE talk_messages SET expires_at = expires_at - interval '61 minutes' WHERE expires_at IS NOT NULL")
			errs = append(errs, err)
		}
		return errors.Join(errs...)
	}
	// left is how many of these messages a server still has the text of, and
	// how many places of expired ones.
	left := func(s *server, room int64) string {
		n, err := s.sql("SELECT count(*) FILTER (WHERE expires_at IS NOT NULL) || ' ' || count(*) FILTER (WHERE kind = 0 AND length(body) = 0) FROM talk_messages WHERE room_id = " + itoa(room))
		if err != nil {
			return err.Error()
		}
		return n
	}
	if err := hour(p.harbor, p.cedar); err != nil {
		return err
	}
	start := time.Now()
	if err := within(3*time.Minute, "gone on harbor and cedar", func() bool {
		return left(p.harbor, p.groupDan) == "0 3" && left(p.cedar, p.groupAna) == "0 3"
	}); err != nil {
		return fmt.Errorf("%w: %s, %s", err, left(p.harbor, p.groupDan), left(p.cedar, p.groupAna))
	}
	p.note("swept %v after their time", time.Since(start).Round(time.Second))
	// Birch comes back with the first two still in it, an hour too late.
	if err := errors.Join(hour(p.birch), p.birch.up(), p.birch.signinAll()); err != nil {
		return err
	}
	if err := within(4*time.Minute, "gone on birch, and the place of the one it missed", func() bool { return left(p.birch, p.groupCy) == "0 3" }); err != nil {
		return fmt.Errorf("%w: %s", err, left(p.birch, p.groupCy))
	}
	texts, err := p.cy.chat(p.groupCy)
	if err != nil {
		return err
	}
	for _, text := range texts {
		if strings.HasPrefix(text, "Gone in an hour") || text == "Birch never has this" {
			return fmt.Errorf("Cy still reads %q", text)
		}
	}
	// Off again; what is written now stays and arrives everywhere.
	if _, err := p.dan.call(204, "PUT", at, map[string]any{"seconds": 0}); err != nil {
		return err
	}
	if err := p.cy.say(p.groupCy, "This stays"); err != nil {
		return err
	}
	_, err = p.ana.has(p.groupAna, "This stays", time.Minute)
	return err
}

// wrongClock sets cedar's clock wrong, by a little, by minutes and by much
// (its Hearth's; its database keeps the right time). What was said meanwhile
// is in both copies once the clock is right.
func wrongClock(p *play) error {
	set := func(by time.Duration) error {
		p.cedar.clock = by
		return errors.Join(p.cedar.stop(), p.cedar.up(), p.cedar.signinAll())
	}
	var errs []error
	for _, by := range []time.Duration{30 * time.Second, 4 * time.Minute, -4 * time.Minute, 20 * time.Minute, -20 * time.Minute} {
		if err := set(by); err != nil {
			return err
		}
		text := fmt.Sprintf("to a clock wrong by %v", by)
		if err := p.dan.say(p.chatDan, text); err != nil {
			return err
		}
		_, there := p.ana.has(p.chatAna, text, 5*time.Second)
		at := time.Now()
		a, err := p.ana.do("POST", "/talk/rooms/"+itoa(p.chatAna)+"/messages", p.ana.message(p.chatAna, "from it"))
		if err != nil {
			return err
		}
		p.note("wrong by %v: a message to it arrives: %v; one from it: %d %s after %v", by, there == nil, a.status, a.code(), time.Since(at).Round(time.Millisecond))
		if by.Abs() < 5*time.Minute && (there != nil || a.status != 200) {
			errs = append(errs, fmt.Errorf("a clock wrong by %v stops the chat", by))
		}
	}
	if err := set(0); err != nil {
		return err
	}
	took, err := p.ana.has(p.chatAna, "to a clock wrong by -20m0s", 5*time.Minute)
	p.note("all there %v after the clock is right", took)
	return errors.Join(append(errs, err, p.same())...)
}

// manyWaiting has cedar away for days with something for it in 60 groups:
// that long, each is tried only every two minutes, and the last try may have
// been just before it came back.
func manyWaiting(p *play) error {
	const groups = 60
	var joiners []map[string]any
	for _, who := range []*person{p.ana, p.cy} {
		id, err := p.harbor.sql("SELECT id FROM users WHERE username = '@" + who.at() + "'")
		if err != nil {
			return err
		}
		joiners = append(joiners, map[string]any{"user": json.Number(id)})
	}
	var rooms []int64
	for i := range groups {
		if i%25 == 0 {
			// So many offers to one person at once are refused otherwise.
			for _, s := range []*server{p.cedar, p.birch} {
				if _, err := docker("", "exec", s.c("kv"), "valkey-cli", "eval", "for _,k in ipairs(redis.call('keys','*:rl:*')) do redis.call('del',k) end return 1", "0"); err != nil {
					return err
				}
			}
		}
		a, err := p.dan.call(200, "POST", "/talk/rooms", map[string]any{"kind": "group", "name": fmt.Sprintf("Wait %d", i), "members": []int64{}, "standard": true})
		if err != nil {
			return err
		}
		if _, err := p.dan.call(204, "POST", "/talk/rooms/"+itoa(a.id())+"/members", map[string]any{"joiners": joiners}); err != nil {
			return err
		}
		rooms = append(rooms, a.id())
	}
	arrived := func(s *server) string {
		n, _ := s.sql("SELECT count(DISTINCT m.room_id) FROM talk_messages m JOIN talk_rooms r ON r.id = m.room_id WHERE m.kind = 1 AND r.name LIKE 'Wait %'")
		return n
	}
	all := func(s *server) func() bool { return func() bool { return arrived(s) == itoa(groups) } }
	if err := within(time.Minute, "the groups are at cedar", func() bool {
		n, _ := p.cedar.sql("SELECT count(*) FROM talk_rooms WHERE name LIKE 'Wait %' AND calls_url IS NOT NULL")
		return n == itoa(groups)
	}); err != nil {
		return err
	}
	if err := p.cedar.stop(); err != nil {
		return err
	}
	var worst time.Duration
	start := time.Now()
	for _, room := range rooms {
		at := time.Now()
		if err := p.dan.say(room, "While cedar is away"); err != nil {
			return err
		}
		worst = max(worst, time.Since(at))
	}
	if err := within(time.Minute, "all are at birch", all(p.birch)); err != nil {
		return err
	}
	p.note("written in %v at most; all at the server that is there after %v", worst.Round(time.Millisecond), time.Since(start).Round(100*time.Millisecond))
	// Both the first try and the one soon after it have failed.
	if err := within(2*time.Minute, "all were tried twice", func() bool {
		n, _ := p.harbor.sql("SELECT count(*) FROM talk_followers f JOIN talk_rooms r ON r.id = f.room_id WHERE r.name LIKE 'Wait %' AND f.tries >= 2 AND f.server = '" + p.cedar.host + "'")
		return n == itoa(groups)
	}); err != nil {
		return err
	}
	if _, err := p.harbor.sql("UPDATE talk_followers SET tries = 200, next_at = now() + interval '2 minutes' WHERE server = '" + p.cedar.host + "'"); err != nil {
		return err
	}
	if err := errors.Join(p.cedar.up(), p.cedar.signinAll()); err != nil {
		return err
	}
	back := time.Now()
	for _, share := range []time.Duration{time.Minute, 5 * time.Minute, 11 * time.Minute} {
		if within(share, "", all(p.cedar)) == nil {
			break
		}
		p.note("%v after it is back: %s of %d", time.Since(back).Round(time.Second), arrived(p.cedar), groups)
	}
	if !all(p.cedar)() {
		return fmt.Errorf("only %s of %d groups have theirs", arrived(p.cedar), groups)
	}
	took := time.Since(back).Round(time.Second)
	p.note("all there %v after it is back", took)
	if took > 4*time.Minute {
		return fmt.Errorf("a server that is back waits %v for what was said", took)
	}
	return nil
}

// startChat has one person ask another to chat, and the other accept.
func startChat(from, to *person) (here, there int64, err error) {
	a, err := from.call(200, "POST", "/talk/far", map[string]any{"address": to.at()})
	if err != nil {
		return 0, 0, err
	}
	here = a.id()
	if a, err = to.call(200, "GET", "/talk/rooms", nil); err != nil {
		return 0, 0, err
	}
	for _, w := range a.list("asking") {
		if w["address"] == from.at() {
			a, err = to.call(200, "POST", "/talk/far/"+itoa(int64(w["id"].(float64)))+"/accept", nil)
			return here, a.id(), err
		}
	}
	return 0, 0, fmt.Errorf("%s is not asked: %s", to.at(), a.raw)
}

func chat(p *play) (err error) {
	if p.chatDan, p.chatAna, err = startChat(p.dan, p.ana); err != nil {
		return err
	}
	if err := within(20*time.Second, "the answer", func() bool { return p.dan.say(p.chatDan, "Are you coming?") == nil }); err != nil {
		return err
	}
	took, err := p.ana.has(p.chatAna, "Are you coming?", 30*time.Second)
	if err != nil {
		return err
	}
	at := time.Now()
	if err := p.ana.say(p.chatAna, "By train"); err != nil {
		return err
	}
	p.note("there after %v; an answer is stored in %v", took, time.Since(at).Round(time.Millisecond))
	_, err = p.dan.has(p.chatDan, "By train", 30*time.Second)
	return err
}

// group is one of Dan's with Ana and Cy.
func group(p *play) error {
	if _, _, err := startChat(p.dan, p.cy); err != nil {
		return err
	}
	a, err := p.dan.call(200, "POST", "/talk/rooms", map[string]any{"kind": "group", "name": "Garden", "members": []int64{}, "standard": true})
	if err != nil {
		return err
	}
	p.groupDan = a.id()
	var joiners []map[string]any
	for _, who := range []*person{p.ana, p.cy} {
		id, err := p.harbor.sql("SELECT id FROM users WHERE username = '@" + who.at() + "'")
		if err != nil {
			return err
		}
		var n int64
		_, _ = fmt.Sscan(id, &n)
		joiners = append(joiners, map[string]any{"user": n})
	}
	if err := within(20*time.Second, "both are added", func() bool {
		a, err = p.dan.do("POST", "/talk/rooms/"+itoa(p.groupDan)+"/members", map[string]any{"joiners": joiners})
		return err == nil && a.status == 204
	}); err != nil {
		return fmt.Errorf("%w: %d %s", err, a.status, a.raw)
	}
	for _, m := range []struct {
		who  *person
		room *int64
	}{{p.ana, &p.groupAna}, {p.cy, &p.groupCy}} {
		if err := within(30*time.Second, "the group at "+m.who.at(), func() bool {
			a, err := m.who.do("GET", "/talk/rooms", nil)
			for _, r := range a.list("rooms") {
				if err == nil && r["name"] == "Garden" {
					*m.room = int64(r["id"].(float64))
				}
			}
			return *m.room != 0
		}); err != nil {
			return err
		}
	}
	if err := p.ana.say(p.groupAna, "Hello from cedar"); err != nil {
		return err
	}
	took, err := p.cy.has(p.groupCy, "Hello from cedar", 30*time.Second)
	p.note("from one follower to the other in %v", took)
	return err
}

func invitation(p *play) error {
	bo, err := p.birch.person("bo", "Bo Lindqvist")
	if err != nil {
		return err
	}
	a, err := bo.call(201, "POST", "/server-invites", nil)
	if err != nil {
		return err
	}
	link, _ := a.body["link"].(string)
	if a, err = p.ana.call(200, "POST", "/server-invites/accept", map[string]any{"invitation": link}); err != nil {
		return err
	}
	if a, err = bo.call(200, "GET", "/server-contacts", nil); err == nil && !strings.Contains(a.raw, p.ana.at()) {
		err = fmt.Errorf("Ana is not among Bo's contacts: %s", a.raw)
	}
	return err
}

// counting gives n bytes, no two blocks of them alike.
type counting struct{ n, at int64 }

func (c *counting) Read(b []byte) (int, error) {
	if c.at >= c.n {
		return 0, io.EOF
	}
	b = b[:min(int64(len(b)), c.n-c.at)]
	for i := range b {
		at := c.at + int64(i)
		b[i] = byte(at ^ at>>8 ^ at>>16 ^ at>>24)
	}
	c.at += int64(len(b))
	return len(b), nil
}

func bigFiles(p *play) error {
	const size = 600 << 20
	if err := p.dan.folder("/Archive"); err != nil {
		return err
	}
	if _, err := p.share("/Archive", 15); err != nil {
		return err
	}
	if err := p.accept("Archive"); err != nil {
		return err
	}
	at := time.Now()
	res, err := p.ana.raw("PUT", "/files/content?path="+q("/Archive/film.bin"), &counting{n: size})
	if err != nil {
		return err
	}
	said, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("600 MB written: %d %s", res.StatusCode, said)
	}
	up := time.Since(at)
	want := sha256.New()
	_, _ = io.Copy(want, &counting{n: size})
	for _, who := range []*person{p.dan, p.ana} {
		at = time.Now()
		if res, err = who.raw("GET", "/files/content?path="+q("/Archive/film.bin"), nil); err != nil {
			return err
		}
		got := sha256.New()
		n, err := io.Copy(got, res.Body)
		_ = res.Body.Close()
		if err != nil || !slices.Equal(got.Sum(nil), want.Sum(nil)) {
			return fmt.Errorf("600 MB read by %s: %d bytes, not the same (%v)", who.at(), n, err)
		}
	}
	p.note("600 MB through the share: written in %v, read in %v", up.Round(100*time.Millisecond), time.Since(at).Round(100*time.Millisecond))
	if err := p.dan.folder("/Archive/many"); err != nil {
		return err
	}
	for i := range 2000 {
		if err := p.dan.put(fmt.Sprintf("/Archive/many/%04d.txt", i), "x"); err != nil {
			return err
		}
	}
	list := func(who *person) (time.Duration, error) {
		at := time.Now()
		a, err := who.call(200, "GET", "/files/list?path="+q("/Archive/many"), nil)
		if err == nil && !strings.Contains(a.raw, "0000.txt") {
			err = fmt.Errorf("the listing: %.200s", a.raw)
		}
		return time.Since(at).Round(time.Millisecond), err
	}
	own, err := list(p.dan)
	if err != nil {
		return err
	}
	cold, err := list(p.ana)
	if err != nil {
		return err
	}
	warm, err := list(p.ana)
	p.note("a folder of 2,000 files: %v at its own server, %v from the other, %v the second time", own, cold, warm)
	return err
}

func followerAway(p *play) error {
	if err := p.cedar.stop(); err != nil {
		return err
	}
	var worst time.Duration
	for i := range 250 {
		at := time.Now()
		if err := p.dan.say(p.chatDan, fmt.Sprintf("away %d", i)); err != nil {
			return err
		}
		worst = max(worst, time.Since(at))
	}
	p.note("written while the other is away: %v at most", worst.Round(time.Millisecond))
	if err := errors.Join(p.cedar.up(), p.cedar.signinAll()); err != nil {
		return err
	}
	took, err := p.ana.has(p.chatAna, "away 249", 4*time.Minute)
	p.note("all there %v after it is back", took)
	return errors.Join(err, p.same())
}

// same compares the two copies of Dan's and Ana's chat.
func (p *play) same() error {
	var one, two []string
	err := within(30*time.Second, "the two copies are the same", func() bool {
		one, _ = p.dan.chat(p.chatDan)
		two, _ = p.ana.chat(p.chatAna)
		return slices.Equal(one, two)
	})
	if err != nil {
		var lacks []string
		for _, t := range one {
			if !slices.Contains(two, t) {
				lacks = append(lacks, t)
			}
		}
		err = fmt.Errorf("%w: %d messages at the chat's own server, %d at the other, which lacks %q", err, len(one), len(two), lacks[:min(len(lacks), 8)])
	}
	return err
}

func hostAway(p *play) error {
	for _, how := range []struct {
		name     string
		off, on  func() error
		patience time.Duration
	}{{"stopped", p.harbor.stop, p.harbor.up, 5 * time.Second}, {"hanging", p.harbor.hang, p.harbor.wake, 15 * time.Second}} {
		if err := how.off(); err != nil {
			return err
		}
		done := make(chan error, 1)
		at := time.Now()
		var refused time.Duration
		go func() {
			a, err := p.ana.do("POST", "/talk/rooms/"+itoa(p.chatAna)+"/messages", p.ana.message(p.chatAna, "to a server that is away"))
			if err == nil && (a.status != 409 || a.code() != "talk_server_away") {
				err = fmt.Errorf("%s: sent to a server that is away: %d %s", how.name, a.status, a.raw)
			}
			refused = time.Since(at)
			done <- err
		}()
		// Meanwhile, Ana's own server.
		var worst time.Duration
		var slowest string
		var err error
		for err == nil && (len(done) == 0 || time.Since(at) < 2*time.Second) {
			for _, path := range []string{"/talk/rooms", "/files/list?path=%2F", "/talk/rooms/" + itoa(p.chatAna) + "/messages"} {
				one := time.Now()
				if _, err = p.ana.call(200, "GET", path, nil); err != nil {
					break
				}
				if took := time.Since(one); took > worst {
					worst, slowest = took, fmt.Sprintf("%s, %v after the start", path, one.Sub(at).Round(time.Millisecond))
				}
			}
		}
		err = errors.Join(err, <-done, how.on())
		p.note("%s: refused after %v; her own chats and files meanwhile %v at most", how.name, refused.Round(100*time.Millisecond), worst.Round(time.Millisecond))
		if err != nil {
			return err
		}
		if refused > how.patience {
			return fmt.Errorf("%s: she waited %v to be told", how.name, refused)
		}
		if worst > time.Second {
			return fmt.Errorf("%s: her own server took %v for %s", how.name, worst, slowest)
		}
	}
	return p.harbor.signinAll()
}

func hanging(p *play) error {
	if err := p.birch.hang(); err != nil {
		return err
	}
	var worst time.Duration
	var err error
	for i := range 5 {
		text := fmt.Sprintf("birch hangs %d", i)
		at := time.Now()
		if err = p.dan.say(p.groupDan, text); err != nil {
			break
		}
		p.note("sent in %v", time.Since(at).Round(time.Millisecond))
		var took time.Duration
		if took, err = p.ana.has(p.groupAna, text, 2*time.Minute); err != nil {
			break
		}
		worst = max(worst, took)
	}
	if err = errors.Join(err, p.birch.wake()); err != nil {
		return err
	}
	p.note("at the server that is there after %v at most", worst)
	if worst > 3*time.Second {
		return fmt.Errorf("a server that hangs held the other's messages up for %v", worst)
	}
	took, err := p.cy.has(p.groupCy, "birch hangs 4", 5*time.Minute)
	p.note("at the one that hung %v after it is back", took)
	return err
}

// chatFiles: a file goes to the group's own server and is fetched from there
// where it is first opened. What was opened once opens without that server.
func chatFiles(p *play) error {
	type place struct {
		who  *person
		room int64
	}
	dan, ana, cy := place{p.dan, p.groupDan}, place{p.ana, p.groupAna}, place{p.cy, p.groupCy}
	attach := func(at place, size int) ([]byte, answer, error) {
		data, err := sealedBytes(size)
		if err != nil {
			return nil, answer{}, err
		}
		a, err := at.who.do("POST", "/talk/rooms/"+itoa(at.room)+"/attachments", string(data))
		return data, a, err
	}
	send := func(at place, name string, size int) ([]byte, error) {
		data, a, err := attach(at, size)
		if err != nil {
			return nil, err
		}
		if a.status != 200 {
			return nil, fmt.Errorf("%s attached: %d %.300s", name, a.status, a.raw)
		}
		m := at.who.payload(at.room, fmt.Sprintf(`{"v":1,"text":%q,"file":{"id":%d,"key":"a","mime":"application/pdf","name":%q,"size":%d}}`, name, a.id(), name, size))
		m["media"] = "file"
		_, err = at.who.call(200, "POST", "/talk/rooms/"+itoa(at.room)+"/messages", m)
		return data, err
	}
	open := func(at place, name string) (int, []byte, time.Duration, error) {
		if _, err := at.who.has(at.room, name, time.Minute); err != nil {
			return 0, nil, 0, err
		}
		id, err := at.who.fileNamed(at.room, name)
		if err != nil {
			return 0, nil, 0, err
		}
		start := time.Now()
		res, err := at.who.raw("GET", "/talk/rooms/"+itoa(at.room)+"/attachments/"+itoa(id), nil)
		if err != nil {
			return 0, nil, 0, err
		}
		defer res.Body.Close()
		got, err := io.ReadAll(res.Body)
		return res.StatusCode, got, time.Since(start).Round(time.Millisecond), err
	}
	opens := func(at place, name string, want []byte) (time.Duration, error) {
		status, got, took, err := open(at, name)
		if err == nil && (status != 200 || !bytes.Equal(got, want)) {
			err = fmt.Errorf("%s opened by %s: %d, %d bytes of %d", name, at.who.at(), status, len(got), len(want))
		}
		return took, err
	}
	const big = 25 << 20
	start := time.Now()
	film, err := send(ana, "film.pdf", big)
	if err != nil {
		return err
	}
	p.note("25 MB attached and sent from a follower in %v", time.Since(start).Round(time.Millisecond))
	for _, at := range []place{dan, cy, cy} {
		took, err := opens(at, "film.pdf", film)
		if err != nil {
			return err
		}
		p.note("opened by %s in %v", at.who.at(), took)
	}
	later, err := send(dan, "later.pdf", 1<<20)
	if err != nil {
		return err
	}
	// Its message is at the others before their server's host goes.
	for _, at := range []place{ana, cy} {
		if _, err := at.who.has(at.room, "later.pdf", time.Minute); err != nil {
			return err
		}
	}
	for _, how := range []struct {
		name     string
		off, on  func() error
		patience time.Duration
	}{{"stopped", p.harbor.stop, p.harbor.up, 5 * time.Second}, {"hanging", p.harbor.hang, p.harbor.wake, 25 * time.Second}} {
		if err := how.off(); err != nil {
			return err
		}
		again, err := opens(cy, "film.pdf", film)
		status, said, refused, oerr := open(cy, "later.pdf")
		if oerr == nil && (status != 409 || !bytes.Contains(said, []byte("talk_server_away"))) {
			oerr = fmt.Errorf("%s: a file not fetched yet: %d %.200s", how.name, status, said)
		}
		at := time.Now()
		_, a, aerr := attach(ana, 1<<20)
		unsent := time.Since(at).Round(time.Millisecond)
		if aerr == nil && (a.status != 409 || a.code() != "talk_server_away") {
			aerr = fmt.Errorf("%s: a file attached: %d %.200s", how.name, a.status, a.raw)
		}
		p.note("%s: one opened before opens in %v; a new one is refused after %v, attaching after %v", how.name, again, refused, unsent)
		if err := errors.Join(err, oerr, aerr, how.on()); err != nil {
			return err
		}
		if worst := max(refused, unsent); worst > how.patience {
			return fmt.Errorf("%s: somebody waited %v to be told", how.name, worst)
		}
	}
	if err := p.harbor.signinAll(); err != nil {
		return err
	}
	for _, at := range []place{ana, cy, dan} {
		took, err := opens(at, "later.pdf", later)
		if err != nil {
			return fmt.Errorf("after it is back: %w", err)
		}
		p.note("after it is back, opened by %s in %v", at.who.at(), took)
	}
	return nil
}

// sealedBytes is a file as a device seals it, near enough: random bytes.
func sealedBytes(size int) ([]byte, error) {
	plain, key := make([]byte, size), make([]byte, 32)
	_, _ = rand.Read(plain)
	_, _ = rand.Read(key)
	var salt [16]byte
	_, _ = rand.Read(salt[:])
	h, err := sealstream.NewHeader(16, salt)
	if err != nil {
		return nil, err
	}
	r, err := sealstream.Encrypt(bytes.NewReader(plain), h, key)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

// fileNamed is the number a file of a chat has on the person's server.
func (p *person) fileNamed(room int64, name string) (int64, error) {
	out, err := p.s.sql("SELECT encode(body, 'hex') FROM talk_messages WHERE kind = 1 AND room_id = " + itoa(room) + " ORDER BY seq DESC LIMIT 50")
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(out, "\n") {
		body, _ := hex.DecodeString(line)
		pl, _ := talk.ParsePlain(body)
		var m struct {
			File struct {
				ID   int64
				Name string
			}
		}
		if _ = json.Unmarshal(pl.Payload, &m); m.File.Name == name {
			return m.File.ID, nil
		}
	}
	return 0, fmt.Errorf("%s has no file %s", p.at(), name)
}

func withdrawnAway(p *play) error {
	if err := errors.Join(p.dan.folder("/Lent"), p.dan.put("/Lent/a.txt", "a")); err != nil {
		return err
	}
	id, err := p.share("/Lent", 1)
	if err != nil {
		return err
	}
	if err := errors.Join(p.accept("Lent"), p.ana.reads("/Lent/a.txt", "a"), p.cedar.stop()); err != nil {
		return err
	}
	if _, err := p.dan.call(204, "DELETE", "/shares/"+itoa(id), nil); err != nil {
		return err
	}
	time.Sleep(2 * time.Second)
	if err := errors.Join(p.cedar.up(), p.cedar.signinAll()); err != nil {
		return err
	}
	if a, err := p.ana.do("GET", "/files/content?path="+q("/Lent/a.txt"), nil); err != nil || a.status == 200 {
		return fmt.Errorf("still read after it was taken back: %d %v", a.status, err)
	}
	return within(3*time.Minute, "the share taken back is gone from Ana's list", func() bool { s, err := p.offered("Lent"); return err == nil && s == nil })
}

func acceptedAway(p *play) error {
	if err := p.dan.put("/late.txt", "late"); err != nil {
		return err
	}
	id, err := p.share("/late.txt", 1)
	if err != nil {
		return err
	}
	if err := p.harbor.stop(); err != nil {
		return err
	}
	at := time.Now()
	err = p.accept("late.txt")
	p.note("accepted in %v", time.Since(at).Round(time.Millisecond))
	if err = errors.Join(err, p.harbor.up(), p.harbor.signinAll()); err != nil {
		return err
	}
	if err := p.ana.reads("/late.txt", "late"); err != nil {
		return err
	}
	return within(3*time.Minute, "Dan's server knows that the share was accepted", func() bool {
		got, _ := p.harbor.sql("SELECT coalesce(remote_id, '') FROM shares WHERE id = " + itoa(id))
		return got == "accepted"
	})
}

func followerRestored(p *play) error {
	if err := p.cedar.backup(); err != nil {
		return err
	}
	for i := range 5 {
		if err := p.dan.say(p.chatDan, fmt.Sprintf("after cedar's backup %d", i)); err != nil {
			return err
		}
	}
	if _, err := p.ana.has(p.chatAna, "after cedar's backup 4", 30*time.Second); err != nil {
		return err
	}
	if err := p.cedar.restore(); err != nil {
		return err
	}
	if err := p.dan.say(p.chatDan, "after cedar's restore"); err != nil {
		return err
	}
	if _, err := p.ana.has(p.chatAna, "after cedar's restore", 3*time.Minute); err != nil {
		return err
	}
	return p.same()
}

func hostRestored(p *play) error {
	if err := p.harbor.backup(); err != nil {
		return err
	}
	for i := range 5 {
		if err := p.dan.say(p.chatDan, fmt.Sprintf("after harbor's backup %d", i)); err != nil {
			return err
		}
	}
	if _, err := p.ana.has(p.chatAna, "after harbor's backup 4", 30*time.Second); err != nil {
		return err
	}
	if err := p.harbor.restore(); err != nil {
		return err
	}
	var err error
	for i := range 3 {
		err = errors.Join(err, p.dan.say(p.chatDan, fmt.Sprintf("after harbor's restore %d", i)))
	}
	if err != nil {
		return err
	}
	for i := range 3 {
		if _, herr := p.ana.has(p.chatAna, fmt.Sprintf("after harbor's restore %d", i), 90*time.Second); herr != nil {
			err = errors.Join(err, herr)
		}
	}
	if serr := p.ana.say(p.chatAna, "Ana after harbor's restore"); serr != nil {
		err = errors.Join(err, serr)
	} else if _, herr := p.dan.has(p.chatDan, "Ana after harbor's restore", 30*time.Second); herr != nil {
		err = errors.Join(err, herr)
	}
	// Unread at Ana's, the group goes on, and a new one is not taken for a
	// chat the restore lost.
	if a, uerr := p.ana.call(200, "GET", "/talk/rooms", nil); uerr != nil {
		err = errors.Join(err, uerr)
	} else {
		for _, r := range a.list("rooms") {
			if int64(r["id"].(float64)) == p.chatAna {
				p.note("unread at Ana's after she answered: %v", r["unread"])
			}
		}
	}
	if gerr := p.dan.say(p.groupDan, "The group after the restore"); gerr != nil {
		return errors.Join(err, gerr)
	}
	_, gerr := p.ana.has(p.groupAna, "The group after the restore", time.Minute)
	return errors.Join(err, gerr)
}

func removed(p *play) error {
	eve, err := p.cedar.person("eve", "Eve Adler")
	if err != nil {
		return err
	}
	room, _, err := startChat(p.dan, eve)
	if err != nil {
		return err
	}
	if err := within(20*time.Second, "the answer", func() bool { return p.dan.say(room, "For the first Eve") == nil }); err != nil {
		return err
	}
	if _, err := docker("", "exec", p.cedar.c("app"), "/bin/fedbed/hearth", "user", "delete", "--username", "eve", "--now"); err != nil {
		return err
	}
	second, err := p.cedar.person("eve", "Another Eve")
	if err != nil {
		return err
	}
	if err := p.dan.say(room, "Is this still you?"); err != nil {
		p.note("written after she is gone: %v", err)
	}
	time.Sleep(5 * time.Second)
	a, err := second.call(200, "GET", "/talk/rooms", nil)
	if err != nil {
		return err
	}
	if n := len(a.list("rooms")) + len(a.list("asking")); n != 0 {
		return fmt.Errorf("the new Eve has %d chats of the one before: %s", n, a.raw)
	}
	here, _, err := startChat(second, p.dan)
	if err != nil {
		return fmt.Errorf("the new Eve asks Dan: %w", err)
	}
	return within(20*time.Second, "the new Eve writes", func() bool { return second.say(here, "I am another Eve") == nil })
}

func newKey(p *play) error {
	if err := errors.Join(p.cedar.stop(), p.cedar.newKey(), p.cedar.up(), p.cedar.signinAll()); err != nil {
		return err
	}
	at := time.Now()
	if err := within(3*time.Minute, "Ana's words are taken with the new key", func() bool { return p.ana.say(p.chatAna, "With a new key") == nil }); err != nil {
		return err
	}
	p.note("taken %v after the start", time.Since(at).Round(time.Second))
	_, err := p.dan.has(p.chatDan, "With a new key", 30*time.Second)
	return err
}
