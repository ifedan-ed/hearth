// Command latency samples what people feel while background work runs
// (docs/performance.md, "Web and jobs apart"): a Files listing, a
// search of one's own files (words only, Hearth's own work; and both
// finders, which embeds the question through LiteLLM) and the Copilot's
// first word (the time to the first text in the tab, and the server's
// own share of it, firstMs). It signs in as one account, the temporary
// one a live check makes, and prints the median and p95 of each.
//
//	LATENCY_PASSWORD=... go run ./scripts/bench/latency -base https://cloud.example -user NAME -n 40
//
// The account needs a file to list and one word to find (-word); the
// Copilot must be on. The samples are spaced (-gap) so the figures are
// of an ordinary person's pace, not of a flood.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// client is one signed-in browser: its cookies, its CSRF token and the
// Origin every changing request carries.
type client struct {
	base string
	hc   *http.Client
	csrf string
}

func signIn(base, user, password string) (*client, error) {
	jar, _ := cookiejar.New(nil)
	c := &client{base: base, hc: &http.Client{Jar: jar, Timeout: 2 * time.Minute}}
	raw, _ := json.Marshal(map[string]string{"login": user, "password": password})
	res, err := c.do("POST", "/api/v1/auth/signin", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var out struct {
		CSRF string `json:"csrf"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return nil, err
	}
	c.csrf = out.CSRF
	return c, nil
}

// do sends one request and fails on anything but 2xx.
func (c *client) do(method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Origin", c.base)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	res, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return nil, fmt.Errorf("%s %s: %s %.200s", method, path, res.Status, b)
	}
	return res, nil
}

// timed is the wall time of a whole request, its body read.
func (c *client) timed(path string) (time.Duration, error) {
	start := time.Now()
	res, err := c.do("GET", path, nil)
	if err != nil {
		return 0, err
	}
	_, err = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	return time.Since(start), err
}

// firstWord asks the Copilot a short question in a new chat and returns
// the time to the first text event and the server's own figure.
func (c *client) firstWord() (wall, server time.Duration, err error) {
	raw, _ := json.Marshal(map[string]any{"chat": 0, "text": "Say hello in two words."})
	start := time.Now()
	res, err := c.do("POST", "/api/v1/copilot/send", bytes.NewReader(raw))
	if err != nil {
		return 0, 0, err
	}
	defer res.Body.Close()
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var ev struct {
			Type    string `json:"type"`
			FirstMs int    `json:"firstMs"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "text":
			if wall == 0 {
				wall = time.Since(start)
			}
		case "done":
			if wall == 0 {
				return 0, 0, errors.New("the turn ended without text")
			}
			return wall, time.Duration(ev.FirstMs) * time.Millisecond, nil
		}
	}
	if err := sc.Err(); err != nil {
		return 0, 0, err
	}
	return 0, 0, errors.New("the turn ended without done")
}

// series is one measured request's samples.
type series struct {
	name string
	d    []time.Duration
}

func (s *series) add(d time.Duration, err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, s.name+":", err)
		return
	}
	s.d = append(s.d, d)
}

func (s series) String() string {
	if len(s.d) == 0 {
		return s.name + ": no samples"
	}
	d := slices.Clone(s.d)
	slices.Sort(d)
	ms := func(x time.Duration) float64 { return float64(x.Microseconds()) / 1000 }
	return fmt.Sprintf("%-28s n %3d  p50 %7.1f ms  p95 %7.1f ms  max %7.1f ms", s.name, len(d),
		ms(d[len(d)/2]), ms(d[min(len(d)-1, len(d)*95/100)]), ms(d[len(d)-1]))
}

func main() {
	base := flag.String("base", "", "Hearth's address, e.g. https://cloud.example")
	user := flag.String("user", "", "the account (its password in LATENCY_PASSWORD)")
	n := flag.Int("n", 40, "samples of each")
	word := flag.String("word", "hearthlatency", "a word one of the account's files holds")
	gap := flag.Duration("gap", 500*time.Millisecond, "pause between rounds")
	copilot := flag.Bool("copilot", true, "also time the Copilot's first word")
	folder := flag.String("folder", "/", "the folder whose listing is timed (a big one shows the listing's own cost)")
	flag.Parse()
	if *base == "" || *user == "" || os.Getenv("LATENCY_PASSWORD") == "" {
		fmt.Fprintln(os.Stderr, "usage: LATENCY_PASSWORD=... latency -base URL -user NAME [-n 40] [-word W]")
		os.Exit(2)
	}
	c, err := signIn(strings.TrimRight(*base, "/"), *user, os.Getenv("LATENCY_PASSWORD"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	q := url.QueryEscape(*word)
	list := series{name: "files listing " + *folder}
	words := series{name: "search (words)"}
	both := series{name: "search (words and meaning)"}
	wall := series{name: "copilot first word (tab)"}
	server := series{name: "copilot first word (server)"}
	for i := range *n {
		list.add(c.timed("/api/v1/files/list?path=" + url.QueryEscape(*folder)))
		words.add(c.timed("/api/v1/index/search?match=words&q=" + q))
		both.add(c.timed("/api/v1/index/search?q=" + q))
		// The Copilot every fourth round: each turn is a real model call.
		if *copilot && i%4 == 0 {
			w, s, err := c.firstWord()
			wall.add(w, err)
			server.add(s, err)
		}
		time.Sleep(*gap)
	}
	for _, s := range []series{list, words, both, wall, server} {
		fmt.Println(s)
	}
}
