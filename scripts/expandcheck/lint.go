package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// The two markers a migration may carry (AGENTS.md, "Migrations: expand
// and contract"). Each needs its reason on the same line; a marker without
// one is a finding of its own.
//
//	-- previous-release-safe: REASON
//	    right above one statement the lint flags: a reviewer's word that
//	    the previous release does not mind it (the contract step: it no
//	    longer uses the old shape; or a check it cannot fail). The lint
//	    lets that statement through; the previous release's binary must
//	    still pass on the new schema, so the word is tested.
//	-- breaks-previous-release: REASON
//	    anywhere in the Up section: the whole file is a declared break.
//	    Nothing is skipped: every check still runs and prints what it
//	    finds, but the run passes, and the release is deployed with the
//	    previous one stopped first.
var (
	safeMarker    = regexp.MustCompile(`(?i)^previous-release-safe:\s*(.*)$`)
	breakMarker   = regexp.MustCompile(`(?im)^\s*--\s*breaks-previous-release:[ \t]*(.*)$`)
	migrationName = regexp.MustCompile(`^(\d+)_.*\.sql$`)
)

// migration is one file of a migrations folder.
type migration struct {
	Name    string
	Version int64
	SQL     string
}

// readMigrations reads a folder's migrations in version order.
func readMigrations(dir string) ([]migration, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []migration
	for _, e := range entries {
		m := migrationName.FindStringSubmatch(e.Name())
		if m == nil || e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		v, _ := strconv.ParseInt(m[1], 10, 64)
		out = append(out, migration{Name: e.Name(), Version: v, SQL: string(b)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

// releaseDiff is how the tree's migrations differ from the previous
// release's: New are the files it adds (what this check is about);
// Changed are released files whose statements differ (a released
// migration never runs again, so a change to it reaches no database that
// has it); Missing are released files the tree lacks (a branch behind
// main, or a deleted migration).
type releaseDiff struct {
	New     []migration
	Changed []string
	Missing []string
}

// diffReleases compares the previous release's migrations with the tree's.
// Comments and layout may change in a released file; statements may not.
func diffReleases(base, head []migration) releaseDiff {
	var d releaseDiff
	byName := map[string]migration{}
	for _, m := range base {
		byName[m.Name] = m
	}
	seen := map[string]bool{}
	for _, m := range head {
		old, ok := byName[m.Name]
		if !ok {
			d.New = append(d.New, m)
			continue
		}
		seen[m.Name] = true
		if statementsOf(old.SQL) != statementsOf(m.SQL) {
			d.Changed = append(d.Changed, m.Name)
		}
	}
	for _, m := range base {
		if !seen[m.Name] {
			d.Missing = append(d.Missing, m.Name)
		}
	}
	return d
}

// layoutSpace is whitespace beside punctuation, which layout alone decides.
var layoutSpace = regexp.MustCompile(`\s*([^\w\s])\s*`)

// statementsOf is a whole file's statements (Up and Down), comments and
// layout removed, for comparing two versions of one file. Strings and
// function bodies count as they are written.
func statementsOf(sql string) string {
	var b strings.Builder
	for _, s := range splitStatements(sql, 1) {
		b.WriteString(layoutSpace.ReplaceAllString(s.Text, "$1"))
		b.WriteString(";\n" + strings.Join(s.Quoted, "\n") + "\n")
	}
	return b.String()
}

// finding is one problem the lint reports.
type finding struct {
	File   string
	Line   int
	Reason string
	// Accepted: inside a file that declares breaks-previous-release.
	Accepted bool
}

func (f finding) String() string {
	s := fmt.Sprintf("%s:%d: %s", f.File, f.Line, f.Reason)
	if f.Accepted {
		s += " (accepted: the file declares breaks-previous-release)"
	}
	return s
}

// shapes is what the new migrations themselves created, in order: changes
// to a table or column made in this same release break nothing the
// previous release uses, since it never knew them.
type shapes struct {
	tables  map[string]bool
	columns map[string]bool // "TABLE.COLUMN"
	objects map[string]bool // "KIND NAME": functions, types, views...
}

func (s shapes) newColumn(table, col string) bool {
	return s.tables[table] || s.columns[table+"."+col]
}

var (
	createTable  = regexp.MustCompile(`^CREATE (?:UNLOGGED |TEMP |TEMPORARY )?TABLE (?:IF NOT EXISTS )?(\S+?)\s*\(`)
	createObject = regexp.MustCompile(`^CREATE (?:OR REPLACE )?(VIEW|MATERIALIZED VIEW|FUNCTION|PROCEDURE|TYPE|DOMAIN|SEQUENCE|TRIGGER|AGGREGATE) (?:IF NOT EXISTS )?([^\s(]+)`)
	dropObject   = regexp.MustCompile(`^DROP (TABLE|VIEW|MATERIALIZED VIEW|FUNCTION|PROCEDURE|TYPE|DOMAIN|SCHEMA|SEQUENCE|TRIGGER|AGGREGATE) (?:IF EXISTS )?(.*?)(?: CASCADE| RESTRICT)?$`)
	dropTrigger  = regexp.MustCompile(`^(\S+) ON (\S+)`)
	alterTable   = regexp.MustCompile(`^ALTER TABLE (?:IF EXISTS )?(?:ONLY )?(\S+) (.*)$`)
	renameAny    = regexp.MustCompile(`^ALTER (?:TABLE|TYPE|VIEW|MATERIALIZED VIEW|FUNCTION|PROCEDURE|SEQUENCE|DOMAIN|SCHEMA|TRIGGER|AGGREGATE) .*\bRENAME\b`)
	uniqueIndex  = regexp.MustCompile(`^CREATE UNIQUE INDEX (?:CONCURRENTLY )?(?:IF NOT EXISTS )?(?:\S+ )?ON (?:ONLY )?(\S+?)\s*(?:USING \S+\s*)?\((.*?)\)`)

	actDropCol   = regexp.MustCompile(`^DROP (?:COLUMN )?(?:IF EXISTS )?(\S+)`)
	actType      = regexp.MustCompile(`^ALTER (?:COLUMN )?(\S+) (?:SET DATA )?TYPE\b`)
	actNotNull   = regexp.MustCompile(`^ALTER (?:COLUMN )?(\S+) SET NOT NULL\b`)
	actDropDef   = regexp.MustCompile(`^ALTER (?:COLUMN )?(\S+) DROP DEFAULT\b`)
	actRenameCol = regexp.MustCompile(`^RENAME (?:COLUMN )?(\S+) TO\b`)
	actAddCol    = regexp.MustCompile(`^ADD (?:COLUMN )?(?:IF NOT EXISTS )?(\S+) (.*)$`)
	actAddCons   = regexp.MustCompile(`^ADD (?:CONSTRAINT \S+ )?(CHECK|UNIQUE|FOREIGN KEY|EXCLUDE|PRIMARY KEY)\b\s*(?:\((.*?)\))?`)
	notNull      = regexp.MustCompile(`\bNOT NULL\b`)
	hasDefault   = regexp.MustCompile(`\b(DEFAULT|GENERATED|SERIAL|BIGSERIAL|SMALLSERIAL)\b`)
)

// dropKeywords are what follows ALTER TABLE ... DROP when it is not a
// column.
var dropKeywords = map[string]bool{"CONSTRAINT": true, "DEFAULT": true, "NOT": true, "IDENTITY": true, "EXPRESSION": true, "INDEX": true}

// statementRisks says why one statement would break the previous release
// ([] when it would not), and records what it creates in seen.
func statementRisks(st string, seen shapes) []string {
	if m := createTable.FindStringSubmatch(st); m != nil {
		seen.tables[m[1]] = true
		return nil
	}
	if m := createObject.FindStringSubmatch(st); m != nil {
		seen.objects[m[1]+" "+m[2]] = true
		return nil
	}
	if m := dropObject.FindStringSubmatch(st); m != nil {
		return dropRisks(m[1], m[2], seen)
	}
	if m := uniqueIndex.FindStringSubmatch(st); m != nil {
		if allNew(m[1], m[2], seen) {
			return nil
		}
		return []string{fmt.Sprintf("adds a unique index to %s: the previous release's writes may break it", strings.ToLower(m[1]))}
	}
	if m := alterTable.FindStringSubmatch(st); m != nil {
		return alterRisks(m[1], m[2], seen)
	}
	if renameAny.MatchString(st) {
		return []string{"renames: the previous release still uses the old name"}
	}
	return nil
}

// dropRisks checks a DROP of one kind of object: a list of names, or for a
// trigger "NAME ON TABLE". What this release created may go again.
func dropRisks(kind, names string, seen shapes) []string {
	var out []string
	if kind == "TRIGGER" {
		if m := dropTrigger.FindStringSubmatch(names); m != nil && (seen.tables[m[2]] || seen.objects["TRIGGER "+m[1]]) {
			return nil
		}
		return []string{fmt.Sprintf("drops trigger %s: the previous release's writes may count on it", strings.ToLower(names))}
	}
	for _, n := range splitTop(names) {
		if i := strings.IndexByte(n, '('); i >= 0 {
			n = strings.TrimSpace(n[:i]) // a function's argument list
		}
		if (kind == "TABLE" && seen.tables[n]) || seen.objects[kind+" "+n] {
			continue
		}
		out = append(out, fmt.Sprintf("drops %s %s, which the previous release may still use", strings.ToLower(kind), strings.ToLower(n)))
	}
	return out
}

// alterRisks checks each action of one ALTER TABLE.
func alterRisks(table, actions string, seen shapes) []string {
	if seen.tables[table] {
		return nil
	}
	t := strings.ToLower(table)
	var out []string
	for _, a := range splitTop(actions) {
		if m := actRenameCol.FindStringSubmatch(a); m != nil || strings.HasPrefix(a, "RENAME ") {
			if m != nil && seen.newColumn(table, m[1]) {
				continue
			}
			out = append(out, fmt.Sprintf("renames in %s: the previous release still uses the old name", t))
			continue
		}
		if m := actDropCol.FindStringSubmatch(a); m != nil && !dropKeywords[m[1]] {
			if !seen.newColumn(table, m[1]) {
				out = append(out, fmt.Sprintf("drops column %s.%s, which the previous release may still read or write", t, strings.ToLower(m[1])))
			}
			continue
		}
		if m := actType.FindStringSubmatch(a); m != nil {
			if !seen.newColumn(table, m[1]) {
				out = append(out, fmt.Sprintf("changes the type of %s.%s under the previous release", t, strings.ToLower(m[1])))
			}
			continue
		}
		if m := actNotNull.FindStringSubmatch(a); m != nil {
			if !seen.newColumn(table, m[1]) {
				out = append(out, fmt.Sprintf("sets NOT NULL on %s.%s: the previous release may write rows without it", t, strings.ToLower(m[1])))
			}
			continue
		}
		if m := actDropDef.FindStringSubmatch(a); m != nil {
			if !seen.newColumn(table, m[1]) {
				out = append(out, fmt.Sprintf("drops the default of %s.%s: the previous release's inserts may leave it out", t, strings.ToLower(m[1])))
			}
			continue
		}
		if m := actAddCons.FindStringSubmatch(a); m != nil {
			if m[2] != "" && allNew(table, m[2], seen) {
				continue
			}
			out = append(out, fmt.Sprintf("adds a %s constraint to %s: the previous release's writes may break it", strings.ToLower(m[1]), t))
			continue
		}
		if m := actAddCol.FindStringSubmatch(a); m != nil {
			seen.columns[table+"."+m[1]] = true
			if notNull.MatchString(m[2]) && !hasDefault.MatchString(m[2]) {
				out = append(out, fmt.Sprintf("adds %s.%s NOT NULL without a default: the previous release's inserts leave it out", t, strings.ToLower(m[1])))
			}
		}
	}
	return out
}

// allNew reports whether every column in a constraint's column list was
// added in this release.
func allNew(table, list string, seen shapes) bool {
	if seen.tables[table] {
		return true
	}
	for _, c := range strings.Split(list, ",") {
		if !seen.newColumn(table, strings.TrimSpace(c)) {
			return false
		}
	}
	return true
}

// lint checks the new migrations in order. Every finding not covered by a
// previous-release-safe marker (or a file's declared break) is reported; so is a
// marker without a reason or on a statement that needs none.
func lint(d releaseDiff) []finding {
	var out []finding
	for _, name := range d.Changed {
		out = append(out, finding{File: name, Line: 1, Reason: "a released migration was changed: it never runs again where it ran; write a new migration instead"})
	}
	for _, name := range d.Missing {
		out = append(out, finding{File: name, Line: 1, Reason: "the previous release has this migration and this tree does not: rebase onto it (or restore a deleted migration)"})
	}
	seen := shapes{tables: map[string]bool{}, columns: map[string]bool{}, objects: map[string]bool{}}
	for _, m := range d.New {
		reason, declared := declaredBreak(m.SQL)
		if declared && reason == "" {
			out = append(out, finding{File: m.Name, Line: 1, Reason: "breaks-previous-release needs its reason on the same line"})
		}
		up, line := upSection(m.SQL)
		for _, st := range splitStatements(up, line) {
			risks := statementRisks(st.Text, seen)
			marker, marked := safeReason(st.Comments)
			switch {
			case marked && marker == "":
				out = append(out, finding{File: m.Name, Line: st.Line, Reason: "previous-release-safe needs its reason on the same line"})
			case marked && len(risks) == 0:
				out = append(out, finding{File: m.Name, Line: st.Line, Reason: "previous-release-safe on a statement the check does not flag: remove it"})
			case marked:
				// A reviewed second step: the lint lets it through.
			default:
				for _, r := range risks {
					out = append(out, finding{File: m.Name, Line: st.Line, Reason: r, Accepted: declared})
				}
			}
		}
	}
	return out
}

// safeReason finds a previous-release-safe marker among a statement's
// comments.
func safeReason(comments []string) (string, bool) {
	for _, c := range comments {
		if m := safeMarker.FindStringSubmatch(c); m != nil {
			return strings.TrimSpace(m[1]), true
		}
	}
	return "", false
}

// declaredBreak finds a file's breaks-previous-release marker in its Up
// section.
func declaredBreak(sql string) (string, bool) {
	up, _ := upSection(sql)
	m := breakMarker.FindStringSubmatch(up)
	if m == nil {
		return "", false
	}
	return strings.TrimSpace(m[1]), true
}

// declaredBreaks lists the new files that declare a break, with reasons.
func declaredBreaks(d releaseDiff) []string {
	var out []string
	for _, m := range d.New {
		if reason, ok := declaredBreak(m.SQL); ok {
			out = append(out, m.Name+": "+reason)
		}
	}
	return out
}
