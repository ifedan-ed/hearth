package httpapi_test

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"
)

// formField is a field as /pdf/{id}/fields lists it.
type formField struct {
	Name     string     `json:"name"`
	Type     string     `json:"type"`
	Page     int        `json:"page"`
	Rect     [4]float64 `json:"rect"`
	Required bool       `json:"required"`
	Options  []any      `json:"options"`
	Widgets  []struct {
		Rect [4]float64 `json:"rect"`
	} `json:"widgets"`
}

func formFields(t *testing.T, c *client, id int64) map[string]formField {
	t.Helper()
	var list struct {
		Fields []formField `json:"fields"`
	}
	r := must(t, c.do("GET", fmt.Sprintf("/api/v1/pdf/%d/fields", id), nil), 200)
	if err := json.Unmarshal(r.raw, &list); err != nil {
		t.Fatal(err)
	}
	out := map[string]formField{}
	for _, f := range list.Fields {
		out[f.Name] = f
	}
	return out
}

// TestPDFPrepareForm is Prepare form's server side
// (docs/plans/prepare-form.md): fields proposed for a flat form where it
// asks to be filled, named from their labels, added where proposed;
// names for a hand-placed field; a field renamed, moved, made required,
// given choices and a text size, several made required at once, deleted;
// each change one step that Undo takes back.
func TestPDFPrepareForm(t *testing.T) {
	e := pdfEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	id := newPDF(t, c, "/", "Form", "Name: ____________________\n\nCity: ____________________")
	edit := func(ops ...map[string]any) resp {
		t.Helper()
		etag := info(t, c, id).body["etag"].(string)
		return c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag, "ops": ops})
	}

	// Find: two text fields, named from their labels, in top-left points
	// (Name above City), writing nothing.
	var found struct {
		Fields []struct {
			Kind string     `json:"kind"`
			Page int        `json:"page"`
			Rect [4]float64 `json:"rect"`
			Name string     `json:"name"`
		} `json:"fields"`
	}
	r := must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/form/find", id), nil), 200)
	if err := json.Unmarshal(r.raw, &found); err != nil {
		t.Fatal(err)
	}
	if len(found.Fields) != 2 || found.Fields[0].Name != "Name" || found.Fields[1].Name != "City" || found.Fields[0].Kind != "text" {
		t.Fatalf("found: %s", r.raw)
	}
	if found.Fields[0].Rect[1] >= found.Fields[1].Rect[1] {
		t.Fatalf("Name should be above City in top-left points: %s", r.raw)
	}
	if len(formFields(t, c, id)) != 0 {
		t.Fatal("find wrote fields")
	}

	// The labels of a box at the City line, and of one far from any text.
	city := found.Fields[1].Rect
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/form/labels", id), map[string]any{"page": 1, "rects": [][4]float64{city, {400, 700, 500, 720}}}), 200)
	var labels struct {
		Names []string `json:"names"`
	}
	_ = json.Unmarshal(r.raw, &labels)
	if len(labels.Names) != 2 || labels.Names[0] != "City" || labels.Names[1] != "" {
		t.Fatalf("labels: %s", r.raw)
	}

	// Added where found: the field's rect is the proposal's.
	adds := []map[string]any{}
	for _, f := range found.Fields {
		adds = append(adds, map[string]any{"op": "add_field", "page": f.Page, "type": "text", "rect": f.Rect, "name": f.Name})
	}
	must(t, edit(adds...), 200)
	ff := formFields(t, c, id)
	for _, f := range found.Fields {
		got := ff[f.Name]
		for i := range 4 {
			if math.Abs(got.Rect[i]-f.Rect[i]) > 0.1 {
				t.Fatalf("%s at %v, found at %v", f.Name, got.Rect, f.Rect)
			}
		}
	}

	// One field: renamed, moved and resized, required, a text size.
	yes := true
	size := 11.0
	moved := [4]float64{100, 300, 300, 324}
	undo := must(t, edit(map[string]any{"op": "field_props", "field": "City", "name": "Town", "rect": moved, "required": yes, "fontSize": size}), 200)
	ff = formFields(t, c, id)
	town, ok := ff["Town"]
	if !ok || !town.Required || math.Abs(town.Rect[0]-100) > 0.1 || math.Abs(town.Rect[3]-324) > 0.1 {
		t.Fatalf("after props: %+v", ff)
	}
	if _, still := ff["City"]; still {
		t.Fatal("the old name is still there")
	}
	// Undo takes the step back.
	if u, _ := undo.body["undo"].(map[string]any); u == nil {
		t.Fatalf("no way back: %s", undo.raw)
	}
	etag := info(t, c, id).body["etag"].(string)
	must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/undo", id), map[string]any{"etag": etag, "undo": undo.body["undo"]}), 200)
	if _, back := formFields(t, c, id)["City"]; !back {
		t.Fatal("undo did not bring City back")
	}

	// Several at once: both required.
	must(t, edit(map[string]any{"op": "field_props", "fields": []string{"Name", "City"}, "required": yes}), 200)
	for _, f := range formFields(t, c, id) {
		if !f.Required {
			t.Fatalf("%s not required", f.Name)
		}
	}
	// Several fields take only required and the size.
	must(t, edit(map[string]any{"op": "field_props", "fields": []string{"Name", "City"}, "name": "X"}), 422)

	// A drop-down given its choices; a radio joining a group.
	must(t, edit(
		map[string]any{"op": "add_field", "page": 1, "type": "combo", "rect": []float64{100, 400, 240, 422}, "name": "Colour", "options": []string{"Red"}},
		map[string]any{"op": "field_props", "field": "Colour", "options": []string{"Red", "Green", "Blue"}},
		map[string]any{"op": "add_field", "page": 1, "type": "radio", "rect": []float64{100, 450, 114, 464}, "name": "Size", "export": "Choice 1"},
		map[string]any{"op": "add_field", "page": 1, "type": "radio", "rect": []float64{130, 450, 144, 464}, "group": "Size", "export": "Choice 2"},
	), 200)
	ff = formFields(t, c, id)
	if len(ff["Colour"].Options) != 3 {
		t.Fatalf("choices: %+v", ff["Colour"])
	}
	if f, ok := ff["Size"]; !ok || f.Type != "radio" || len(ff) != 4 || len(f.Widgets) != 2 {
		t.Fatalf("radio group: %+v", ff)
	}
	// One button of the group moved: taken out and put back with its value.
	must(t, edit(
		map[string]any{"op": "delete_field", "field": "Size", "widget": 2},
		map[string]any{"op": "add_field", "page": 1, "type": "radio", "rect": []float64{130, 480, 144, 494}, "group": "Size", "export": "Choice 2"},
	), 200)
	ff = formFields(t, c, id)
	if w := ff["Size"].Widgets; len(w) != 2 || math.Abs(w[1].Rect[1]-480) > 0.1 {
		t.Fatalf("moved radio: %+v", ff["Size"])
	}

	// Deleted.
	must(t, edit(map[string]any{"op": "delete_field", "field": "Colour"}), 200)
	if _, still := formFields(t, c, id)["Colour"]; still {
		t.Fatal("Colour is still there")
	}
	// A field too small, and a field not named.
	must(t, edit(map[string]any{"op": "field_props", "field": "Name", "rect": []float64{0, 0, 2, 2}}), 422)
	must(t, edit(map[string]any{"op": "delete_field"}), 422)
}
