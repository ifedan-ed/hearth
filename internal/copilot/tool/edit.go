package tool

import (
	"fmt"
	"strings"
)

// EditText makes a text edit the model asked for, the one way every
// action that rewrites text does it (edit_file, edit_space_page): either
// the whole new text, in the argument named whole, or "edits", a list of
// {find, replace} where each find must occur exactly once, so the place
// changed is never a guess. where names the text in refusals ("the
// file", "the page").
func EditText(old string, a Args, whole, where string) (string, error) {
	if _, ok := a[whole]; ok {
		if _, both := a["edits"]; both {
			return "", Refuse("give edits or " + whole + ", not both")
		}
		return a.Raw(whole), nil
	}
	list, _ := a["edits"].([]any)
	if len(list) == 0 {
		return "", Refuse("give edits (find and replace) or the whole new " + whole)
	}
	text := old
	for i, e := range list {
		ed, _ := e.(map[string]any)
		find, _ := ed["find"].(string)
		repl, _ := ed["replace"].(string)
		if find == "" {
			return "", Refuse(fmt.Sprintf("edit %d has nothing to find", i+1))
		}
		switch k := strings.Count(text, find); k {
		case 1:
			text = strings.Replace(text, find, repl, 1)
		case 0:
			return "", Refuse(fmt.Sprintf("edit %d: %q is not in %s", i+1, OneLine(find, 80), where))
		default:
			return "", Refuse(fmt.Sprintf("edit %d: %q occurs %d times; include more of the text around it", i+1, OneLine(find, 80), k))
		}
	}
	return text, nil
}

// EditsParam is the JSON Schema of the "edits" argument EditText reads.
const EditsParam = `"edits":{"type":"array","items":{"type":"object","properties":{"find":{"type":"string"},"replace":{"type":"string"}},"required":["find","replace"]}}`
