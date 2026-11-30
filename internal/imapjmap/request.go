package imapjmap

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"hearth/internal/jmap"
)

// A request in progress: the responses so far (for result references) and
// the ids objects were created with (for "#creationId" references).
type exchange struct {
	responses []jmap.Invocation
	// decoded caches responses as generic JSON for JSON-pointer lookups.
	decoded map[string]any
	created map[string]string
}

// methodErr is a method-level error; every other error from a handler is
// turned into serverFail with its message.
func methodErr(typ, desc string) error { return &jmap.MethodError{Type: typ, Description: desc} }

// reply is what a handler answers: one response, and sometimes a second
// one under the same call id (onSuccessUpdateEmail's implicit Email/set).
type reply struct {
	name  string
	args  any
	extra []jmap.Invocation
}

type handlerFunc func(ctx context.Context, x *exchange, args json.RawMessage) (reply, error)

// resolveArgs replaces every "#name" argument with what its result
// reference points at (RFC 8620 3.7). A reference to a call that failed,
// or a path that does not resolve, is invalidResultReference.
func (x *exchange) resolveArgs(raw json.RawMessage) (json.RawMessage, error) {
	var args map[string]json.RawMessage
	if len(raw) == 0 {
		return json.RawMessage("{}"), nil
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, methodErr("invalidArguments", "arguments are not an object")
	}
	changed := false
	for k, v := range args {
		if !strings.HasPrefix(k, "#") {
			continue
		}
		var ref jmap.Ref
		if err := json.Unmarshal(v, &ref); err != nil {
			return nil, methodErr("invalidResultReference", k)
		}
		val, err := x.lookup(ref)
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(val)
		delete(args, k)
		args[k[1:]] = b
		changed = true
	}
	if !changed {
		return raw, nil
	}
	return json.Marshal(args)
}

func (x *exchange) lookup(ref jmap.Ref) (any, error) {
	for i := len(x.responses) - 1; i >= 0; i-- {
		r := x.responses[i]
		if r.ID != ref.ResultOf || r.Name != ref.Name {
			continue
		}
		key := r.ID + "\x00" + r.Name
		doc, ok := x.decoded[key]
		if !ok {
			if err := json.Unmarshal(r.Args, &doc); err != nil {
				return nil, methodErr("invalidResultReference", ref.Path)
			}
			x.decoded[key] = doc
		}
		v, err := pointer(doc, ref.Path)
		if err != nil {
			return nil, methodErr("invalidResultReference", err.Error())
		}
		return v, nil
	}
	return nil, methodErr("invalidResultReference", "no response "+ref.ResultOf+" "+ref.Name)
}

// pointer evaluates a JSON pointer with JMAP's "*" extension: "*" over an
// array maps the rest of the path over every item and flattens arrays
// that come back, so /list/*/emailIds is one list of ids.
func pointer(doc any, path string) (any, error) {
	if path == "" || path == "/" {
		return doc, nil
	}
	if !strings.HasPrefix(path, "/") {
		return nil, errors.New("path must start with /")
	}
	tokens := strings.Split(path[1:], "/")
	return walk(doc, tokens)
}

func walk(v any, tokens []string) (any, error) {
	if len(tokens) == 0 {
		return v, nil
	}
	tok := strings.NewReplacer("~1", "/", "~0", "~").Replace(tokens[0])
	switch n := v.(type) {
	case map[string]any:
		next, ok := n[tok]
		if !ok {
			return nil, errors.New("no " + tok)
		}
		return walk(next, tokens[1:])
	case []any:
		if tok == "*" {
			out := []any{}
			for _, item := range n {
				r, err := walk(item, tokens[1:])
				if err != nil {
					return nil, err
				}
				if arr, ok := r.([]any); ok {
					out = append(out, arr...)
				} else {
					out = append(out, r)
				}
			}
			return out, nil
		}
		i, err := strconv.Atoi(tok)
		if err != nil || i < 0 || i >= len(n) {
			return nil, errors.New("bad index " + tok)
		}
		return walk(n[i], tokens[1:])
	}
	return nil, errors.New("cannot descend into a value")
}

// id turns "#creationId" into the id that creation got; anything else is
// itself. ok is false for a creation id this request never made.
func (x *exchange) id(s string) (string, bool) {
	if !strings.HasPrefix(s, "#") {
		return s, true
	}
	v, ok := x.created[s[1:]]
	return v, ok
}

// record notes the ids a /set created, for later "#name" references.
func (x *exchange) record(created map[string]map[string]any) {
	for k, obj := range created {
		if id, ok := obj["id"].(string); ok {
			x.created[k] = id
		}
	}
}

// decode reads resolved arguments into a method's own struct.
func decode(raw json.RawMessage, into any) error {
	if err := json.Unmarshal(raw, into); err != nil {
		return methodErr("invalidArguments", err.Error())
	}
	return nil
}
