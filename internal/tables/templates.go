package tables

import "hearth/internal/tables/cols"

// Templates: what a new table starts with, so it is useful at once
// (SharePoint's list templates).

// templateColumn is a column a table template adds.
type templateColumn struct {
	key, title, kind string
	required         bool
	settings         cols.ColumnSettings
}

var priority = cols.ColumnSettings{Choices: []string{"High", "Normal", "Low"}}

// templates are the columns each template adds after Title.
var templates = map[string][]templateColumn{
	"custom":  nil,
	"form":    nil,
	"answers": nil,
	"tasks": {
		{"status", "Status", "choice", false, cols.ColumnSettings{Choices: []string{"Not started", "In progress", "Completed"}}},
		{"priority", "Priority", "choice", false, priority},
		{"assigned_to", "Assigned to", "person", false, cols.ColumnSettings{}},
		{"due_date", "Due date", "date", false, cols.ColumnSettings{}},
	},
	"issues": {
		{"status", "Status", "choice", false, cols.ColumnSettings{Choices: []string{"Active", "Resolved", "Closed"}}},
		{"priority", "Priority", "choice", false, priority},
		{"assigned_to", "Assigned to", "person", false, cols.ColumnSettings{}},
		{"description", "Description", "note", false, cols.ColumnSettings{}},
	},
	"links": {
		{"url", "Address", "url", true, cols.ColumnSettings{}},
		{"notes", "Notes", "note", false, cols.ColumnSettings{}},
	},
	"contacts": {
		{"email", "Email", "email", false, cols.ColumnSettings{}},
		{"phone", "Phone", "phone", false, cols.ColumnSettings{}},
		{"company", "Company", "text", false, cols.ColumnSettings{}},
	},
	"events": {
		{"start", "Start", "datetime", true, cols.ColumnSettings{}},
		{"end", "End", "datetime", false, cols.ColumnSettings{}},
		{"location", "Location", "text", false, cols.ColumnSettings{}},
		{"description", "Description", "note", false, cols.ColumnSettings{}},
	},
}

// titleColumn is the column every table starts with, under the key
// "title": the row's name, which must be given, except in a form's
// answers (internal/forms), where it holds who answered, empty when
// nobody signed in did.
func titleColumn(template string) templateColumn {
	if template == "answers" {
		return templateColumn{"title", "Respondent", "text", false, cols.ColumnSettings{}}
	}
	return templateColumn{"title", "Title", "text", true, cols.ColumnSettings{}}
}
