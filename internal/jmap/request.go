package jmap

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// Reading a request the way the mail server reads it. Hearth looks into
// requests it passes on (the read audit, the Sender check of group
// mailboxes) and must see what the server will act on. encoding/json
// differs from a JMAP server in two ways a client could use to show
// Hearth one request and the server another: it matches struct keys in
// any letter case ("methodcalls" fills MethodCalls; the server reads
// only "methodCalls"), and of a key given twice it keeps the last (the
// server may act on both, or the first). MethodCalls refuses both.

// ErrAmbiguousRequest is a request that two readers could read
// differently: a key repeated in any object, or a top-level key that is
// "methodCalls" in other letter case.
var ErrAmbiguousRequest = errors.New("jmap: a key repeated or written in another letter case")

// ErrNotRequest is a body that is not a JSON object.
var ErrNotRequest = errors.New("jmap: not a request")

// MethodCalls are a request's method calls, read from exactly the
// "methodCalls" member, each as its raw elements (name, arguments, call
// id). Objects within them are then safe to read into maps (exact keys,
// none repeated).
func MethodCalls(raw []byte) ([][]json.RawMessage, error) {
	repeated, err := repeatedKey(raw)
	if err != nil {
		return nil, ErrNotRequest
	}
	if repeated {
		return nil, ErrAmbiguousRequest
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		return nil, ErrNotRequest
	}
	for k := range top {
		if k != "methodCalls" && strings.EqualFold(k, "methodCalls") {
			return nil, ErrAmbiguousRequest
		}
	}
	calls, ok := top["methodCalls"]
	if !ok {
		return nil, nil
	}
	var out [][]json.RawMessage
	if json.Unmarshal(calls, &out) != nil {
		return nil, ErrNotRequest
	}
	return out, nil
}

// repeatedKey says whether any object in the JSON value repeats a key
// (keys compared after their escapes are decoded, as a server does). It
// walks the tokens, keeping the keys seen in each open object.
func repeatedKey(raw []byte) (bool, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	// One frame per open object or array; keys is nil for an array.
	type frame struct {
		keys    map[string]bool
		wantKey bool
	}
	var stack []*frame
	// valueDone: a value ended; an object around it now expects a key.
	valueDone := func() {
		if n := len(stack); n > 0 && stack[n-1].keys != nil {
			stack[n-1].wantKey = true
		}
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if n := len(stack); n > 0 && stack[n-1].keys != nil && stack[n-1].wantKey {
			if tok == json.Delim('}') {
				stack = stack[:n-1]
				valueDone()
				continue
			}
			k, _ := tok.(string)
			if stack[n-1].keys[k] {
				return true, nil
			}
			stack[n-1].keys[k] = true
			stack[n-1].wantKey = false
			continue
		}
		switch tok {
		case json.Delim('{'):
			stack = append(stack, &frame{keys: map[string]bool{}, wantKey: true})
		case json.Delim('['):
			stack = append(stack, &frame{})
		case json.Delim(']'):
			stack = stack[:len(stack)-1]
			valueDone()
		default:
			valueDone()
		}
	}
}
