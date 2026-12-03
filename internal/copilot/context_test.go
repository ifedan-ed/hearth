package copilot

import (
	"strings"
	"testing"
)

// TestPersonContext: what a turn tells of the person and the project:
// nothing for someone with none of it (a plain turn's instructions stay
// as they were), the memory only while on, a project only when it has
// instructions or files, and each project file once.
func TestPersonContext(t *testing.T) {
	if got := (personContext{memoryOn: true}).lines(); got != "" {
		t.Fatalf("empty context said %q", got)
	}
	c := personContext{instructions: "Answer in French.", memoryOn: true, memory: "Likes tea.", project: []string{"Garden", "Beds"},
		projectRules: "Use metric units.", projectFiles: projectFilesOf([]byte(`[[{"id":1,"name":"Plan.md","path":"/Plan.md"}],[{"id":1,"name":"Plan.md","path":"/Plan.md"},{"id":2,"name":"Soil.csv","path":"/Beds/Soil.csv"}]]`))}
	got := c.lines()
	for _, want := range []string{"Answer in French.", "Likes tea.", "project Garden › Beds", "Use metric units.", "- Plan.md (/Plan.md)", "- Soil.csv (/Beds/Soil.csv)"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "Plan.md (/Plan.md)") != 1 {
		t.Errorf("a file twice:\n%s", got)
	}
	c.memoryOn = false
	if strings.Contains(c.lines(), "Likes tea.") {
		t.Error("memory told while off")
	}
	if got := (personContext{project: []string{"Plain"}}).lines(); got != "" {
		t.Errorf("an ordinary folder told as a project: %q", got)
	}
}
