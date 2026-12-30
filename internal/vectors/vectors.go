// Package vectors is Hearth's client for its own Qdrant: one collection
// per Client, over Qdrant's REST API. The content index (internal/index)
// uses it; what a point means and how searches are filtered stays with
// the caller.
//
// Why REST and a small client of our own rather than Qdrant's gRPC
// library: Hearth needs a dozen calls (make a collection and its payload
// indexes, write, delete by filter, query, group, scroll, count, set
// payload), all JSON, and the REST shapes are what Qdrant documents
// first; a generated gRPC client would add a large dependency for that.
package vectors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"hearth/internal/telemetry"
)

// ErrVectors wraps every failure to reach Qdrant (down, refused the key,
// a server error), so callers can say "the vector store is not
// reachable" without matching strings.
var ErrVectors = errors.New("the vector store is not reachable")

// Client is one collection of one Qdrant.
type Client struct {
	baseURL, apiKey, collection string
	http                        *http.Client
	ok                          atomic.Bool
}

// New is a client for collection on the Qdrant at baseURL.
func New(baseURL, apiKey, collection string) *Client {
	c := &Client{baseURL: strings.TrimRight(baseURL, "/"), apiKey: apiKey, collection: collection,
		http: &http.Client{Timeout: 60 * time.Second, Transport: telemetry.Transport("qdrant", nil)}}
	c.ok.Store(true)
	return c
}

// Collection is the collection's name.
func (c *Client) Collection() string { return c.collection }

// Healthy is the outcome of the last call the caller waited for (true
// before any).
func (c *Client) Healthy() bool { return c.ok.Load() }

// Do sends one request about the collection (path is after
// /collections/<name>). A missing collection or point (404) is not an
// error: the status says so.
func (c *Client) Do(ctx context.Context, method, path string, body, out any) (int, error) {
	return c.call(ctx, method, "/"+c.collection+path, body, out)
}

// call sends one request (path is after /collections).
func (c *Client) call(ctx context.Context, method, path string, body, out any) (int, error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+"/collections"+path, reader)
	if err != nil {
		return 0, err
	}
	req.Header.Set("api-key", c.apiKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// A call its caller gave up says nothing about the store.
		if ctx.Err() == nil {
			c.ok.Store(false)
		}
		return 0, fmt.Errorf("%w: %v", ErrVectors, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		c.ok.Store(false)
		return resp.StatusCode, fmt.Errorf("%w: HTTP %d: %s", ErrVectors, resp.StatusCode, shorten(data))
	}
	c.ok.Store(true)
	if resp.StatusCode == http.StatusNotFound {
		return resp.StatusCode, nil
	}
	if resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("qdrant %s %s: HTTP %d: %s", method, path, resp.StatusCode, shorten(data))
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, fmt.Errorf("qdrant: bad answer: %w", err)
		}
	}
	return resp.StatusCode, nil
}

// Spec is how a collection is made.
type Spec struct {
	// Size is the vectors' length (the model's dimension).
	Size int
	// Keyword are the payload fields filtered on, indexed as keywords;
	// Integer the ones indexed as integers (folder ids, dates).
	Keyword, Integer []string
	// Tenant, when set, is the keyword field every search filters by
	// (mail's user, the content index's scope). Qdrant then keeps each
	// tenant's points together on disk (is_tenant) and builds a graph per
	// tenant instead of one for all (m 0, payload_m 16): its layout for
	// many tenants, each searched alone (docs/copilot-v2.md, "Meaning:
	// one collection, a graph per scope").
	Tenant string
	// Unlinked are fields of Keyword and Integer that only narrow a
	// search and get no links of their own in the graph (Qdrant's
	// enable_hnsw false): per-document ids, dates, names. Every indexed
	// field otherwise gets a small graph per value with enough points,
	// built and kept for nothing when no search walks it.
	Unlinked []string
}

// payloadM is the links a point gets in its tenant's graph (and in the
// graph of each linked field's value): Qdrant's usual m.
const payloadM = 16

// indexes are the payload indexes s asks for, as Qdrant's create-index
// bodies.
func (s Spec) indexes() []map[string]any {
	var idx []map[string]any
	if s.Tenant != "" {
		idx = append(idx, map[string]any{"field_name": s.Tenant, "field_schema": map[string]any{"type": "keyword", "is_tenant": true}})
	}
	add := func(f, kind string) {
		var schema any = kind
		if slices.Contains(s.Unlinked, f) {
			schema = map[string]any{"type": kind, "enable_hnsw": false}
		}
		idx = append(idx, map[string]any{"field_name": f, "field_schema": schema})
	}
	for _, f := range s.Keyword {
		add(f, "keyword")
	}
	for _, f := range s.Integer {
		add(f, "integer")
	}
	return idx
}

// collectionInfo is what Ensure and Matches read of a collection.
type collectionInfo struct {
	Result struct {
		Config struct {
			Params struct {
				Vectors struct {
					Size int `json:"size"`
				} `json:"vectors"`
			} `json:"params"`
			HNSW struct {
				M        int  `json:"m"`
				PayloadM *int `json:"payload_m"`
			} `json:"hnsw_config"`
		} `json:"config"`
		Schema map[string]struct {
			DataType string `json:"data_type"`
			Params   struct {
				IsTenant   *bool `json:"is_tenant"`
				EnableHNSW *bool `json:"enable_hnsw"`
			} `json:"params"`
		} `json:"payload_schema"`
	} `json:"result"`
}

// Ensure makes the collection and its payload indexes when missing. An
// existing collection of another vector size means the model changed:
// vectors of two models side by side would make search quietly wrong, so
// that is refused.
func (c *Client) Ensure(ctx context.Context, s Spec) error {
	var info collectionInfo
	status, err := c.Do(ctx, http.MethodGet, "", nil, &info)
	if err != nil {
		return err
	}
	if status == http.StatusOK {
		if got := info.Result.Config.Params.Vectors.Size; got != s.Size {
			return fmt.Errorf("collection %q holds %d-dimensional vectors but the model gives %d; a new model needs a new collection", c.collection, got, s.Size)
		}
	} else {
		body := map[string]any{
			"vectors":         map[string]any{"size": s.Size, "distance": "Cosine"},
			"on_disk_payload": true,
		}
		if s.Tenant != "" {
			// No graph across tenants: every search names its tenants.
			body["hnsw_config"] = map[string]any{"payload_m": payloadM, "m": 0}
		}
		if _, err := c.Do(ctx, http.MethodPut, "", body, nil); err != nil {
			return err
		}
	}
	// Made before any point is written, so the graph is built with them
	// (an index added later needs the graph built again).
	for _, i := range s.indexes() {
		if _, err := c.Do(ctx, http.MethodPut, "/index?wait=true", i, nil); err != nil {
			return err
		}
	}
	return nil
}

// Matches reports whether the collection exists and whether it is made
// as s says: the vector size, the tenant layout (m 0 with payload links,
// the tenant field marked) and every payload index with its links on or
// off. A collection made by an older Hearth fails it; the caller makes it
// again (the content index drops it and embeds again).
func (c *Client) Matches(ctx context.Context, s Spec) (exists, same bool, err error) {
	var info collectionInfo
	status, err := c.Do(ctx, http.MethodGet, "", nil, &info)
	if err != nil || status != http.StatusOK {
		return false, false, err
	}
	r := info.Result
	if r.Config.Params.Vectors.Size != s.Size {
		return true, false, nil
	}
	if s.Tenant != "" {
		pm := r.Config.HNSW.PayloadM
		if r.Config.HNSW.M != 0 || pm == nil || *pm != payloadM {
			return true, false, nil
		}
		if t, ok := r.Schema[s.Tenant]; !ok || t.Params.IsTenant == nil || !*t.Params.IsTenant {
			return true, false, nil
		}
	}
	check := func(f, kind string) bool {
		got, ok := r.Schema[f]
		if !ok || got.DataType != kind {
			return false
		}
		linked := got.Params.EnableHNSW == nil || *got.Params.EnableHNSW
		return linked == !slices.Contains(s.Unlinked, f)
	}
	for _, f := range s.Keyword {
		if !check(f, "keyword") {
			return true, false, nil
		}
	}
	for _, f := range s.Integer {
		if !check(f, "integer") {
			return true, false, nil
		}
	}
	return true, true, nil
}

// Drop deletes the collection (a model changed; tests).
func (c *Client) Drop(ctx context.Context) error {
	_, err := c.Do(ctx, http.MethodDelete, "", nil, nil)
	return err
}

// Ping checks the collection answers.
func (c *Client) Ping(ctx context.Context) error {
	status, err := c.Do(ctx, http.MethodGet, "", nil, nil)
	if err == nil && status == http.StatusNotFound {
		return c.missing()
	}
	return err
}

func (c *Client) missing() error {
	c.ok.Store(false)
	return fmt.Errorf("%w: collection %q is missing", ErrVectors, c.collection)
}

// Point is one vector and what it is about. ID is a UUID (Qdrant takes
// UUIDs or unsigned integers; callers derive one from what the point
// is, so writing it again replaces it).
type Point struct {
	ID      string
	Vector  []float32
	Payload map[string]any
}

// Upsert writes points, waiting so a search right after sees them.
func (c *Client) Upsert(ctx context.Context, points []Point) error {
	if len(points) == 0 {
		return nil
	}
	ps := make([]map[string]any, len(points))
	for i, p := range points {
		ps[i] = map[string]any{"id": p.ID, "vector": p.Vector, "payload": p.Payload}
	}
	status, err := c.Do(ctx, http.MethodPut, "/points?wait=true", map[string]any{"points": ps}, nil)
	if err == nil && status == http.StatusNotFound {
		// Written nowhere: the caller must not mark them as there.
		return c.missing()
	}
	return err
}

// Filter is a Qdrant filter: every Must, at least one Should (when any),
// no MustNot.
type Filter struct {
	Must    []any `json:"must,omitempty"`
	Should  []any `json:"should,omitempty"`
	MustNot []any `json:"must_not,omitempty"`
}

// Match is a condition: field equals value.
func Match(field string, value any) map[string]any {
	return map[string]any{"key": field, "match": map[string]any{"value": value}}
}

// MatchAny is a condition: field is one of values (for an array field:
// holds one of them).
func MatchAny[T string | int64](field string, values []T) map[string]any {
	return map[string]any{"key": field, "match": map[string]any{"any": values}}
}

// Delete removes the points matching f.
func (c *Client) Delete(ctx context.Context, f Filter) error {
	_, err := c.Do(ctx, http.MethodPost, "/points/delete?wait=true", map[string]any{"filter": f}, nil)
	return err
}

// SetPayload sets fields of the points matching f, keeping their others
// (a document moved: its folders change, its vectors do not).
func (c *Client) SetPayload(ctx context.Context, payload map[string]any, f Filter) error {
	_, err := c.Do(ctx, http.MethodPost, "/points/payload?wait=true", map[string]any{"payload": payload, "filter": f}, nil)
	return err
}

// Hit is one point found, with its payload.
type Hit struct {
	ID      json.RawMessage `json:"id"`
	Score   float64         `json:"score"`
	Payload map[string]any  `json:"payload"`
	Vector  []float32       `json:"vector"`
}

// Query is the nearest points to vector that match f, best first.
func (c *Client) Query(ctx context.Context, vector []float32, f Filter, limit int, withPayload bool) ([]Hit, error) {
	var out struct {
		Result struct {
			Points []Hit `json:"points"`
		} `json:"result"`
	}
	_, err := c.Do(ctx, http.MethodPost, "/points/query", map[string]any{
		"query": vector, "filter": f, "limit": limit, "with_payload": withPayload,
	}, &out)
	return out.Result.Points, err
}

// Search is one search of a batch.
type Search struct {
	Filter Filter
	Limit  int
	// MinScore drops points less similar than it (Qdrant's
	// score_threshold); 0 keeps every point.
	MinScore float64
	// Exact searches every point the filter keeps instead of walking the
	// graph (tests compare the graph's answers with it).
	Exact bool
}

// QueryBatch runs several searches for one vector in one request, each
// with its own filter, and gives each one's points, best first. The
// content index asks each tenant alone this way, so every search walks
// one tenant's graph. fields are the payload fields wanted with each
// point (none: no payload).
func (c *Client) QueryBatch(ctx context.Context, vector []float32, searches []Search, fields []string) ([][]Hit, error) {
	if len(searches) == 0 {
		return nil, nil
	}
	body := make([]map[string]any, len(searches))
	for i, s := range searches {
		var payload any = false
		if len(fields) > 0 {
			payload = fields
		}
		q := map[string]any{"query": vector, "filter": s.Filter, "limit": s.Limit, "with_payload": payload}
		if s.MinScore > 0 {
			q["score_threshold"] = s.MinScore
		}
		if s.Exact {
			q["params"] = map[string]any{"exact": true}
		}
		body[i] = q
	}
	var out struct {
		Result []struct {
			Points []Hit `json:"points"`
		} `json:"result"`
	}
	if _, err := c.Do(ctx, http.MethodPost, "/points/query/batch", map[string]any{"searches": body}, &out); err != nil {
		return nil, err
	}
	if len(out.Result) != len(searches) {
		return nil, fmt.Errorf("qdrant: %d answers to %d searches", len(out.Result), len(searches))
	}
	res := make([][]Hit, len(searches))
	for i, r := range out.Result {
		res[i] = r.Points
	}
	return res, nil
}

// Group is one group of a grouped query: its key and its best points.
type Group struct {
	ID   json.RawMessage `json:"id"`
	Hits []Hit           `json:"hits"`
}

// Groups runs a grouped query (body as Qdrant's /points/query/groups
// takes it): the best points per value of a payload field.
func (c *Client) Groups(ctx context.Context, body map[string]any) ([]Group, error) {
	var out struct {
		Result struct {
			Groups []Group `json:"groups"`
		} `json:"result"`
	}
	_, err := c.Do(ctx, http.MethodPost, "/points/query/groups", body, &out)
	return out.Result.Groups, err
}

// Scroll lists up to limit points matching f (with their vectors when
// asked): copying a document's vectors to its copy, reading a mail's
// chunks.
func (c *Client) Scroll(ctx context.Context, f Filter, limit int, withVector bool) ([]Hit, error) {
	var out struct {
		Result struct {
			Points []Hit `json:"points"`
		} `json:"result"`
	}
	_, err := c.Do(ctx, http.MethodPost, "/points/scroll", map[string]any{
		"filter": f, "limit": limit, "with_payload": true, "with_vector": withVector,
	}, &out)
	return out.Result.Points, err
}

// Page is one step of a walk over every point: up to limit points from
// the point from on (nil: the first), with these payload fields and no
// vectors. next is where the following page starts, nil after the last.
// Points are in the order of their ids, whatever is written or deleted
// between two pages.
func (c *Client) Page(ctx context.Context, from *string, limit int, fields []string) (hits []Hit, next *string, err error) {
	var out struct {
		Result struct {
			Points []Hit   `json:"points"`
			Next   *string `json:"next_page_offset"`
		} `json:"result"`
	}
	_, err = c.Do(ctx, http.MethodPost, "/points/scroll", map[string]any{
		"offset": from, "limit": limit, "with_payload": fields, "with_vector": false,
	}, &out)
	return out.Result.Points, out.Result.Next, err
}

// Collections are the names of every collection of the Qdrant at baseURL.
func Collections(ctx context.Context, baseURL, apiKey string) ([]string, error) {
	var out struct {
		Result struct {
			Collections []struct {
				Name string `json:"name"`
			} `json:"collections"`
		} `json:"result"`
	}
	_, err := New(baseURL, apiKey, "").call(ctx, http.MethodGet, "", nil, &out)
	names := make([]string, len(out.Result.Collections))
	for i, c := range out.Result.Collections {
		names[i] = c.Name
	}
	return names, err
}

// Count is how many points match f, exactly.
func (c *Client) Count(ctx context.Context, f Filter) (int, error) {
	var out struct {
		Result struct {
			Count int `json:"count"`
		} `json:"result"`
	}
	_, err := c.Do(ctx, http.MethodPost, "/points/count", map[string]any{"filter": f, "exact": true}, &out)
	return out.Result.Count, err
}

// shorten keeps an error body readable in a log line.
func shorten(b []byte) string {
	if len(b) > 300 {
		return string(b[:300]) + "…"
	}
	return string(b)
}
