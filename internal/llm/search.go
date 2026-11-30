package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// Web search through LiteLLM's search tools (POST /v1/search/<tool>, the
// Perplexity search shape): the provider (Exa, Tavily, a SearXNG ...) and
// its key live in LiteLLM, which counts the cost; Hearth names the tool
// an admin chose and never a provider (docs/copilot-v2.md, C2, "Web").

// SearchResult is one page a search found.
type SearchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
	// Date is when the page says it was published, as the provider
	// gives it ("" unknown).
	Date string `json:"date,omitempty"`
}

// SearchTools are the search tools LiteLLM offers, by name, sorted.
func (c *Client) SearchTools(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL("/v1/search/tools"), nil)
	if err != nil {
		return nil, err
	}
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != http.StatusOK {
		return nil, &Error{Status: res.StatusCode, Reason: Reason(body)}
	}
	var out struct {
		Data []struct {
			Name string `json:"search_tool_name"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("llm: search tools: %w", err)
	}
	names := []string{}
	for _, d := range out.Data {
		if d.Name != "" {
			names = append(names, d.Name)
		}
	}
	sort.Strings(names)
	return names, nil
}

// Search asks one search tool for up to max results.
func (c *Client) Search(ctx context.Context, tool, query string, max int) ([]SearchResult, error) {
	raw, _ := json.Marshal(map[string]any{"query": query, "max_results": max})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL("/v1/search/"+url.PathEscape(tool)), bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode != http.StatusOK {
		return nil, &Error{Status: res.StatusCode, Reason: Reason(body)}
	}
	var out struct {
		Results []SearchResult `json:"results"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("llm: search: %w", err)
	}
	var keep []SearchResult
	for _, r := range out.Results {
		if strings.HasPrefix(r.URL, "http://") || strings.HasPrefix(r.URL, "https://") {
			keep = append(keep, r)
		}
	}
	if len(keep) > max {
		keep = keep[:max]
	}
	return keep, nil
}
