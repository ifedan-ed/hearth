package run

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// The counting proxy sits between the Hearth under test and LiteLLM and
// writes one line per model call (when it ended, the model, tokens in
// and out, the price LiteLLM's /model/info gives, how long it took), so
// an answers run knows each question's model calls, tokens and cost
// without Hearth keeping any of it. It passes every request and answer
// through unchanged, streaming as it comes.

// Usage is the model calls made in a span of time.
type Usage struct {
	Calls, Prompt, Completion int
	CostUSD                   float64
	// Seconds the calls took together (rerank and embedding calls
	// included, so a reranker's added time shows).
	Seconds float64
	// ByMode: the same split by the kind of call (chat, rerank,
	// embedding), for the per-arm report.
	ByMode map[string]float64
}

// call is one line of the proxy's log.
type call struct {
	End        time.Time `json:"end"`
	Path       string    `json:"path"`
	Model      string    `json:"model"`
	Prompt     int       `json:"prompt"`
	Completion int       `json:"completion"`
	CostUSD    float64   `json:"costUsd"`
	Ms         int64     `json:"ms"`
}

type price struct{ in, out float64 }

// Proxy forwards to upstream (LiteLLM) and logs calls to a file.
type Proxy struct {
	upstream string
	hc       *http.Client
	mu       sync.Mutex
	log      *os.File
	prices   map[string]price
}

// NewProxy starts logging to logPath; key is used once to read the
// models' prices from /model/info (its value is never logged).
func NewProxy(upstream, logPath, key string) (*Proxy, error) {
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	p := &Proxy{upstream: strings.TrimRight(upstream, "/"), hc: &http.Client{}, log: f, prices: map[string]price{}}
	req, _ := http.NewRequest("GET", p.upstream+"/model/info", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	if res, err := p.hc.Do(req); err == nil {
		var info struct {
			Data []struct {
				Name string `json:"model_name"`
				Info struct {
					In  float64 `json:"input_cost_per_token"`
					Out float64 `json:"output_cost_per_token"`
				} `json:"model_info"`
			} `json:"data"`
		}
		_ = json.NewDecoder(res.Body).Decode(&info)
		res.Body.Close()
		for _, d := range info.Data {
			p.prices[d.Name] = price{d.Info.In, d.Info.Out}
		}
	}
	return p, nil
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	body, _ := io.ReadAll(r.Body)
	var model struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(body, &model)
	req, err := http.NewRequestWithContext(r.Context(), r.Method, p.upstream+r.URL.RequestURI(), bytes.NewReader(body))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	req.Header = r.Header.Clone()
	res, err := p.hc.Do(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	for k, v := range res.Header {
		w.Header()[k] = v
	}
	w.WriteHeader(res.StatusCode)
	f, _ := w.(http.Flusher)
	// Pass every line on as it comes, noting a usage block (the last
	// event of a stream, or the whole body of a plain answer).
	var prompt, completion int
	rd := bufio.NewReader(res.Body)
	for {
		line, err := rd.ReadBytes('\n')
		if len(line) > 0 {
			_, _ = w.Write(line)
			if f != nil {
				f.Flush()
			}
			// Chat calls report "usage"; rerank calls (Jina, Voyage)
			// their tokens under "meta".
			if bytes.Contains(line, []byte(`"usage"`)) || bytes.Contains(line, []byte(`"billed_units"`)) {
				var u struct {
					Usage struct {
						Prompt     int `json:"prompt_tokens"`
						Completion int `json:"completion_tokens"`
						Total      int `json:"total_tokens"`
					} `json:"usage"`
					Meta struct {
						Billed struct {
							Total int `json:"total_tokens"`
						} `json:"billed_units"`
					} `json:"meta"`
				}
				if json.Unmarshal(bytes.TrimPrefix(bytes.TrimSpace(line), []byte("data: ")), &u) == nil {
					prompt, completion = u.Usage.Prompt, u.Usage.Completion
					if prompt == 0 && completion == 0 {
						prompt = max(u.Usage.Total, u.Meta.Billed.Total)
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	if r.URL.Path == "/model/info" || r.Method == http.MethodGet {
		return
	}
	pr := p.prices[model.Model]
	c := call{End: time.Now(), Path: r.URL.Path, Model: model.Model, Prompt: prompt, Completion: completion,
		CostUSD: float64(prompt)*pr.in + float64(completion)*pr.out, Ms: time.Since(start).Milliseconds()}
	raw, _ := json.Marshal(c)
	p.mu.Lock()
	_, _ = p.log.Write(append(raw, '\n'))
	p.mu.Unlock()
}

// ReadUsage sums the calls in a proxy log that ended between from and
// to.
func ReadUsage(logPath string, from, to time.Time) Usage {
	u := Usage{ByMode: map[string]float64{}}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		return u
	}
	for _, line := range bytes.Split(raw, []byte("\n")) {
		var c call
		if json.Unmarshal(line, &c) != nil || c.End.Before(from) || c.End.After(to) {
			continue
		}
		u.Calls++
		u.Prompt += c.Prompt
		u.Completion += c.Completion
		u.CostUSD += c.CostUSD
		u.Seconds += float64(c.Ms) / 1000
		u.ByMode[modeOf(c.Path)] += float64(c.Ms) / 1000
	}
	return u
}

// modeOf names a call by its path.
func modeOf(p string) string {
	switch {
	case strings.Contains(p, "rerank"):
		return "rerank"
	case strings.Contains(p, "embedding"):
		return "embedding"
	}
	return "chat"
}
