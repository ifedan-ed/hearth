package notes

import "testing"

// TestMarkDefault: which folder is the default (decisions.md, 2026-12-09,
// "Notes' default folder"), on lists as Notebooks answers them.
func TestMarkDefault(t *testing.T) {
	sec := func(id int64, name string) NoteSection { return NoteSection{ID: id, Name: name} }
	cases := []struct {
		name  string
		books []Notebook
		want  int64 // the default section's id; 0: none
	}{
		{name: "none yet", books: []Notebook{{ID: 1, Name: "Work", Sections: []NoteSection{sec(11, "General")}}}},
		{name: "the notebook Notes wins over an earlier one", want: 21, books: []Notebook{
			{ID: 1, Name: "Work", Sections: []NoteSection{sec(11, "Notes")}},
			{ID: 2, Name: "Notes", Sections: []NoteSection{sec(20, "General"), sec(21, "Notes")}},
		}},
		{name: "else the first own notebook with a Notes section", want: 31, books: []Notebook{
			{ID: 1, Name: "Notes", Sections: []NoteSection{sec(11, "General")}},
			{ID: 3, Name: "Diary", Sections: []NoteSection{sec(31, "Notes")}},
			{ID: 4, Name: "Work", Sections: []NoteSection{sec(41, "Notes")}},
		}},
		{name: "a shared notebook never", want: 41, books: []Notebook{
			{ID: 2, Name: "Notes", Shared: true, Sections: []NoteSection{sec(21, "Notes")}},
			{ID: 4, Name: "Work", Sections: []NoteSection{sec(41, "Notes")}},
		}},
		{name: "names are exact", books: []Notebook{{ID: 2, Name: "notes", Sections: []NoteSection{sec(21, "notes")}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			i, j := markDefault(c.books)
			var got int64
			marked := 0
			for _, nb := range c.books {
				for _, sc := range nb.Sections {
					if sc.Default {
						got = sc.ID
						marked++
						if !nb.Default {
							t.Errorf("section %d marked, its notebook %d not", sc.ID, nb.ID)
						}
					}
				}
				if nb.Default {
					marked++
				}
			}
			if got != c.want {
				t.Fatalf("default %d, want %d", got, c.want)
			}
			if c.want == 0 && (i != -1 || j != -1 || marked != 0) {
				t.Fatalf("none expected: %d %d, %d marked", i, j, marked)
			}
			if c.want != 0 && (marked != 2 || c.books[i].Sections[j].ID != c.want) {
				t.Fatalf("%d marked, position %d %d", marked, i, j)
			}
		})
	}
}
