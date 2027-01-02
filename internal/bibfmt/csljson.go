package bibfmt

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"hearth/internal/csl"
)

// CSL-JSON is an array of csl.Item (what Zotero, Pandoc and citation.js
// write). A single item, {"items": [...]} and an object of items keyed
// by id are read too, since tools write those. The citation key lives in
// "citation-key" and tags in "keyword" (comma-separated), so those two
// become Entry.Key and Entry.Tags; notes, files and collections have no
// place in CSL-JSON and are not written.

func readCSLJSON(in *input, b *builder) error {
	dec := json.NewDecoder(bufio.NewReader(in))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		if err == io.EOF {
			return nil
		}
		return readError(b, err)
	}
	switch tok {
	case json.Delim('['):
		return readCSLArray(dec, b)
	case json.Delim('{'):
		return readCSLObject(dec, b)
	}
	b.problem(0, "not CSL-JSON: it starts with %v", tok)
	return nil
}

// readError turns a decoder's failure into a problem, unless it is the
// input's limit, which Read reports.
func readError(b *builder, err error) error {
	if err == errOver {
		return err
	}
	b.problem(0, "the file could not be read past a fault: %v", err)
	return nil
}

func readCSLArray(dec *json.Decoder, b *builder) error {
	for dec.More() {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return readError(b, err)
		}
		if err := addCSLItem(b, raw); err != nil {
			return err
		}
	}
	return nil
}

// readCSLObject reads what follows a top-level "{": an "items" array, one
// item, or items keyed by id. It is one item when its first field, or its
// id, type or title wherever it stands, is not an object.
func readCSLObject(dec *json.Decoder, b *builder) error {
	type field struct {
		key string
		val json.RawMessage
	}
	var fields []field
	var fault error
	one := false
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			fault = err
			break
		}
		key, _ := keyTok.(string)
		if len(fields) == 0 && key == "items" {
			if t, err := dec.Token(); err != nil || t != json.Delim('[') {
				b.problem(0, `"items" is not a list`)
				return nil
			}
			return readCSLArray(dec, b)
		}
		var raw json.RawMessage
		if fault = dec.Decode(&raw); fault != nil {
			break
		}
		if !bytes.HasPrefix(raw, []byte("{")) && (len(fields) == 0 || key == "id" || key == "type" || key == "title") {
			one = true
		}
		fields = append(fields, field{key, raw})
	}
	if one && fault == nil {
		var buf bytes.Buffer
		for i, f := range fields {
			name, _ := json.Marshal(f.key)
			buf.WriteByte("{,"[min(i, 1)])
			buf.Write(name)
			buf.WriteByte(':')
			buf.Write(f.val)
		}
		buf.WriteByte('}')
		return addCSLItem(b, buf.Bytes())
	}
	if !one {
		for _, f := range fields {
			if err := addCSLItem(b, f.val); err != nil {
				return err
			}
		}
	}
	if fault != nil {
		return readError(b, fault)
	}
	return nil
}

// addCSLItem decodes one item and adds its entry.
func addCSLItem(b *builder, raw []byte) error {
	rec := b.next()
	var it csl.Item
	if err := json.Unmarshal(raw, &it); err != nil {
		b.problem(rec, "not a CSL item, skipped")
		return nil
	}
	e := Entry{Item: it, Key: getText(&it, "citation-key")}
	for _, v := range []string{"title", "abstract", "note"} {
		setText(&e.Item, v, b.text(rec, v, getText(&e.Item, v)))
	}
	if kw := getText(&e.Item, "keyword"); kw != "" {
		sep := ","
		if strings.Contains(kw, ";") {
			sep = ";" // written so when a tag holds a comma
		}
		e.Tags = strings.Split(kw, sep)
		delete(e.Item.Extra, "keyword")
	}
	if e.Item.Note != "" {
		e.Item.Note = idLines(&e.Item, e.Item.Note)
	}
	return b.add(rec, e)
}

func writeCSLJSON(w io.Writer, entries []Entry) error {
	items := make([]csl.Item, len(entries))
	used := map[string]bool{}
	for i, e := range entries {
		it := e.Item
		it.Extra = maps.Clone(it.Extra)
		it.Type = cslType(it.Type)
		if e.Key != "" {
			setText(&it, "citation-key", e.Key)
		}
		if len(e.Tags) > 0 {
			sep := ", "
			if slices.ContainsFunc(e.Tags, func(t string) bool { return strings.Contains(t, ",") }) {
				sep = "; "
			}
			setText(&it, "keyword", strings.Join(e.Tags, sep))
		}
		// CSL-JSON items need an id, unique in the file.
		id := firstNonEmpty(it.ID, e.Key, fmt.Sprintf("item-%d", i+1))
		for n := 2; used[id]; n++ {
			id = fmt.Sprintf("%s-%d", firstNonEmpty(it.ID, e.Key, "item"), n)
		}
		used[id] = true
		it.ID = id
		items[i] = it
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(items)
}
