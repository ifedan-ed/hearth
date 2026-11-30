package load

import (
	"bufio"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

// The content index's effect on the app (docs/copilot-v2.md C7,
// "Indexing": ordinary requests within 10 % of idle p95 during a
// backfill, a saved file findable in under 60 s). Sampled while the
// index reads the corpus just loaded, and again once it is idle: a Files
// listing (the top of Ada's files) and a Copilot turn with the stand-in
// model (the server's own figure for the first word, which is Hearth's
// share of it).

// Sampler takes one sample of each request.
type Sampler struct {
	ada              *Client
	Listing, FirstMs []time.Duration
}

// NewSampler signs Ada in for sampling.
func NewSampler(s Settings) (*Sampler, error) {
	ada, err := SignIn(s.Base, AdaUser, s.Password)
	if err != nil {
		return nil, err
	}
	return &Sampler{ada: ada}, nil
}

// Sample takes one Files listing and one Copilot turn.
func (sm *Sampler) Sample() error {
	start := time.Now()
	if _, err := sm.ada.Do("GET", "/api/v1/files/list?path=%2F", "", nil); err != nil {
		return err
	}
	sm.Listing = append(sm.Listing, time.Since(start))
	res, err := sm.ada.Stream("/api/v1/copilot/send", map[string]any{"chat": 0, "text": "hello"})
	if err != nil {
		return err
	}
	defer res.Body.Close()
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok || !strings.Contains(line, `"type":"done"`) {
			continue
		}
		var ms int
		if i := strings.Index(line, `"firstMs":`); i >= 0 {
			_, _ = fmt.Sscanf(line[i+len(`"firstMs":`):], "%d", &ms)
		}
		sm.FirstMs = append(sm.FirstMs, time.Duration(ms)*time.Millisecond)
		break
	}
	return sc.Err()
}

// P95 is the 95th percentile and the median of samples.
func P95(d []time.Duration) (p50, p95 time.Duration) {
	if len(d) == 0 {
		return 0, 0
	}
	s := slices.Clone(d)
	slices.Sort(s)
	return s[len(s)/2], s[min(len(s)-1, len(s)*95/100)]
}

// SaveToFindable uploads a new file as Ada and times until her content
// search finds a word only it holds, n times.
func SaveToFindable(s Settings, n int) ([]time.Duration, error) {
	ada, err := SignIn(s.Base, AdaUser, s.Password)
	if err != nil {
		return nil, err
	}
	var out []time.Duration
	for i := range n {
		word := fmt.Sprintf("quillfeather%dx%d", time.Now().UnixNano()%100000, i)
		p := "/speed-" + word + ".txt"
		start := time.Now()
		if _, err := ada.Do("PUT", "/api/v1/files/content?path="+url.QueryEscape(p), "text/plain",
			strings.NewReader("A note written to time the index: "+word+".")); err != nil {
			return nil, err
		}
		for {
			var r struct {
				Hits []any `json:"hits"`
			}
			if err := ada.JSON("GET", "/api/v1/index/search?match=words&q="+url.QueryEscape(word), nil, &r); err != nil {
				return nil, err
			}
			if len(r.Hits) > 0 {
				out = append(out, time.Since(start))
				break
			}
			if time.Since(start) > 5*time.Minute {
				return out, fmt.Errorf("%s not findable after 5 minutes", p)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	return out, nil
}
