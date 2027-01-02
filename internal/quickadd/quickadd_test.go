package quickadd

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// The fixed clock: Wednesday 2 December 2026, 10:30 in London.
var (
	london = mustZone("Europe/London")
	now    = time.Date(2026, 12, 2, 10, 30, 0, 0, london)
	names  = Names{Lists: []string{"Errands", "Home Office", "Work"}, Sections: []string{"Phone calls", "Shop"}}
)

func mustZone(n string) *time.Location {
	l, err := time.LoadLocation(n)
	if err != nil {
		panic(err)
	}
	return l
}

// want is a reading in short: the title, the due ("2026-12-03" for a day,
// "2026-12-03 09:00" for a time in London, "" for none) and the rule.
type want struct {
	title, due, rule string
}

func dueText(r Result) string {
	if !r.HasDue {
		return ""
	}
	if r.AllDay {
		return r.Due.Format("2006-01-02")
	}
	return r.Due.In(london).Format("2006-01-02 15:04")
}

func TestDatesAndTimes(t *testing.T) {
	for line, w := range map[string]want{
		"Buy milk":                         {"Buy milk", "", ""},
		"Buy milk today":                   {"Buy milk", "2026-12-02", ""},
		"Buy milk tod":                     {"Buy milk", "2026-12-02", ""},
		"Buy milk tomorrow":                {"Buy milk", "2026-12-03", ""},
		"Buy milk tmr":                     {"Buy milk", "2026-12-03", ""},
		"tomorrow 9am Call the bank":       {"Call the bank", "2026-12-03 09:00", ""},
		"Call the bank tomorrow at 9am":    {"Call the bank", "2026-12-03 09:00", ""},
		"Call the bank tomorrow at 9:30pm": {"Call the bank", "2026-12-03 21:30", ""},
		"Call the bank tomorrow 9 am":      {"Call the bank", "2026-12-03 09:00", ""},
		"Call the bank tomorrow at 17:00":  {"Call the bank", "2026-12-03 17:00", ""},
		"Call the bank tomorrow at 5":      {"Call the bank", "2026-12-03 05:00", ""},
		"Call the bank tomorrow morning":   {"Call the bank", "2026-12-03 09:00", ""},
		"Call the bank tomorrow noon":      {"Call the bank", "2026-12-03 12:00", ""},
		"Call the bank 12am tomorrow":      {"Call the bank", "2026-12-03 00:00", ""},
		"Take the bins out tonight":        {"Take the bins out", "2026-12-02 19:00", ""},
		// A time alone: today while it is ahead, else tomorrow.
		"Call mum tonight 8pm":          {"Call mum", "2026-12-02 20:00", ""},
		"Call mum 8pm tonight":          {"Call mum", "2026-12-02 20:00", ""},
		"Call mum tonight at 8":         {"Call mum", "2026-12-02 20:00", ""},
		"Dentist tomorrow morning 8am":  {"Dentist", "2026-12-03 08:00", ""},
		"Dentist tomorrow morning at 8": {"Dentist", "2026-12-03 08:00", ""},
		"Stand-up at 11am":              {"Stand-up", "2026-12-02 11:00", ""},
		"Stand-up 9am":                  {"Stand-up", "2026-12-03 09:00", ""},
		// Weekdays: the next one after today; "next" is next week's.
		"Report fri":            {"Report", "2026-12-04", ""},
		"Report friday":         {"Report", "2026-12-04", ""},
		"Report on friday":      {"Report", "2026-12-04", ""},
		"Report by fri":         {"Report", "2026-12-04", ""},
		"Report this fri":       {"Report", "2026-12-04", ""},
		"Report next fri":       {"Report", "2026-12-11", ""},
		"Report next monday":    {"Report", "2026-12-07", ""},
		"Report wed":            {"Report", "2026-12-09", ""},
		"Report next wednesday": {"Report", "2026-12-09", ""},
		"Report thurs 2pm":      {"Report", "2026-12-03 14:00", ""},
		"Report next week":      {"Report", "2026-12-07", ""},
		"Report next month":     {"Report", "2027-01-01", ""},
		"Report next year":      {"Report", "2027-01-01", ""},
		"Clean this weekend":    {"Clean", "2026-12-05", ""},
		// Amounts.
		"Renew in 3 days":     {"Renew", "2026-12-05", ""},
		"Renew in a week":     {"Renew", "2026-12-09", ""},
		"Renew in 2 weeks":    {"Renew", "2026-12-16", ""},
		"Renew in 1 month":    {"Renew", "2027-01-02", ""},
		"Renew in 2 years":    {"Renew", "2028-12-02", ""},
		"Check in 3 hours":    {"Check", "2026-12-02 13:30", ""},
		"Check in an hour":    {"Check", "2026-12-02 11:30", ""},
		"Check in 20 minutes": {"Check", "2026-12-02 10:50", ""},
		// Dates by name and number; a day passed this year is next year's.
		"Party 5 dec":                 {"Party", "2026-12-05", ""},
		"Party dec 5":                 {"Party", "2026-12-05", ""},
		"Party december 5th":          {"Party", "2026-12-05", ""},
		"Party 5th of december":       {"Party", "2026-12-05", ""},
		"Party on 24 dec at 7pm":      {"Party", "2026-12-24 19:00", ""},
		"Party jan 3":                 {"Party", "2027-01-03", ""},
		"Party 1 dec":                 {"Party", "2027-12-01", ""},
		"Party 5 dec 2027":            {"Party", "2027-12-05", ""},
		"Party 2026-12-20":            {"Party", "2026-12-20", ""},
		"Party 2026-12-20 18:30":      {"Party", "2026-12-20 18:30", ""},
		"Party feb 29":                {"Party", "2028-02-29", ""},
		"Party feb 29 2027":           {"Party feb 29 2027", "", ""},
		"Party 31 june":               {"Party 31 june", "", ""},
		"May the force be with you":   {"May the force be with you", "", ""},
		"Read chapter 5":              {"Read chapter 5", "", ""},
		"Meet Sam at the station":     {"Meet Sam at the station", "", ""},
		"Pay 50 by card":              {"Pay 50 by card", "", ""},
		"Book 2 tickets in advance":   {"Book 2 tickets in advance", "", ""},
		"Only the first: fri and sat": {"Only the first: and sat", "2026-12-04", ""},
	} {
		got := Parse(line, now, names)
		if g := (want{got.Title, dueText(got), got.RRule}); g != w {
			t.Errorf("%q: got %+v, want %+v", line, g, w)
		}
	}
}

func TestRepeats(t *testing.T) {
	for line, w := range map[string]want{
		"Water plants every day":            {"Water plants", "2026-12-02", "FREQ=DAILY"},
		"Water plants daily":                {"Water plants", "2026-12-02", "FREQ=DAILY"},
		"Water plants every 3 days":         {"Water plants", "2026-12-02", "FREQ=DAILY;INTERVAL=3"},
		"Water plants every other day":      {"Water plants", "2026-12-02", "FREQ=DAILY;INTERVAL=2"},
		"Stand-up every weekday at 9am":     {"Stand-up", "2026-12-03 09:00", "FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR"},
		"Stand-up every weekday at 11am":    {"Stand-up", "2026-12-02 11:00", "FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR"},
		"Lie in every weekend":              {"Lie in", "2026-12-05", "FREQ=WEEKLY;BYDAY=SA,SU"},
		"Bins every monday":                 {"Bins", "2026-12-07", "FREQ=WEEKLY;BYDAY=MO"},
		"Bins every wed":                    {"Bins", "2026-12-02", "FREQ=WEEKLY;BYDAY=WE"},
		"Gym every mon, wed and fri at 7am": {"Gym", "2026-12-04 07:00", "FREQ=WEEKLY;BYDAY=MO,WE,FR"},
		"Gym every tue and thu":             {"Gym", "2026-12-03", "FREQ=WEEKLY;BYDAY=TU,TH"},
		"Review every other friday":         {"Review", "2026-12-04", "FREQ=WEEKLY;INTERVAL=2;BYDAY=FR"},
		"Review every other monday":         {"Review", "2026-12-07", "FREQ=WEEKLY;INTERVAL=2;BYDAY=MO"},
		"Review every 3 mon":                {"Review", "2026-12-07", "FREQ=WEEKLY;INTERVAL=3;BYDAY=MO"},
		"Review every week":                 {"Review", "2026-12-02", "FREQ=WEEKLY"},
		"Review weekly":                     {"Review", "2026-12-02", "FREQ=WEEKLY"},
		"Review every 2 weeks":              {"Review", "2026-12-02", "FREQ=WEEKLY;INTERVAL=2"},
		"Rent every month":                  {"Rent", "2026-12-02", "FREQ=MONTHLY"},
		"Rent every 15th":                   {"Rent", "2026-12-15", "FREQ=MONTHLY;BYMONTHDAY=15"},
		"Rent every 1st":                    {"Rent", "2027-01-01", "FREQ=MONTHLY;BYMONTHDAY=1"},
		"Rent monthly":                      {"Rent", "2026-12-02", "FREQ=MONTHLY"},
		"Rent every 3 months":               {"Rent", "2026-12-02", "FREQ=MONTHLY;INTERVAL=3"},
		"Birthday every 5 dec":              {"Birthday", "2026-12-05", "FREQ=YEARLY;BYMONTH=12;BYMONTHDAY=5"},
		"Birthday every jan 3":              {"Birthday", "2027-01-03", "FREQ=YEARLY;BYMONTH=1;BYMONTHDAY=3"},
		"Taxes every year":                  {"Taxes", "2026-12-02", "FREQ=YEARLY"},
		"Taxes yearly":                      {"Taxes", "2026-12-02", "FREQ=YEARLY"},
		"Every so often":                    {"Every so often", "", ""},
		"Pills every day at 8pm":            {"Pills", "2026-12-02 20:00", "FREQ=DAILY"},
		"Pills every day at 8am":            {"Pills", "2026-12-03 08:00", "FREQ=DAILY"},
		// A day beside the repeat is where it starts.
		"Call the bank tomorrow 9am every mon": {"Call the bank", "2026-12-07 09:00", "FREQ=WEEKLY;BYDAY=MO"},
		"Call every wed today at 9am":          {"Call", "2026-12-09 09:00", "FREQ=WEEKLY;BYDAY=WE"},
		"Water every 3 days starting friday":   {"Water", "2026-12-04", "FREQ=DAILY;INTERVAL=3"},
		"Rent 10 jan every month":              {"Rent", "2027-01-10", "FREQ=MONTHLY"},
	} {
		got := Parse(line, now, names)
		if g := (want{got.Title, dueText(got), got.RRule}); g != w {
			t.Errorf("%q: got %+v, want %+v", line, g, w)
		}
	}
}

func TestTokens(t *testing.T) {
	r := Parse("Call the bank tomorrow 9am #errands /phone calls @money @2fa p1", now, names)
	if r.Title != "Call the bank" || r.List != "Errands" || r.Section != "Phone calls" || !reflect.DeepEqual(r.Labels, []string{"money", "2fa"}) ||
		r.Priority != 1 || !r.HasPriority {
		t.Fatalf("%+v", r)
	}
	// The longest list name wins; an unknown #word stays in the title.
	if r := Parse("Print #home office", now, names); r.List != "Home Office" || r.Title != "Print" {
		t.Fatalf("%+v", r)
	}
	if r := Parse("Print #garden", now, names); r.List != "" || r.Title != "Print #garden" {
		t.Fatalf("%+v", r)
	}
	if r := Parse("Mail ada@example.org", now, names); len(r.Labels) != 0 || r.Title != "Mail ada@example.org" {
		t.Fatalf("%+v", r)
	}
	for line, p := range map[string]int{"x p1": 1, "x p2": 5, "x p3": 9, "x p4": 0, "x !!!": 1, "x !!": 5, "x !": 9, "x !high": 1, "x !low": 9} {
		if r := Parse(line, now, names); r.Priority != p || !r.HasPriority || r.Title != "x" {
			t.Errorf("%q: %+v", line, r)
		}
	}
	if r := Parse("Stop!", now, names); r.HasPriority || r.Title != "Stop!" {
		t.Fatalf("%+v", r)
	}
}

// Spans are where each part is, in UTF-16 units, so the browser marks the
// right letters even after an emoji or an accent.
func TestSpans(t *testing.T) {
	line := "Café 🎉 tomorrow 9am #Work p2"
	r := Parse(line, now, names)
	type part struct {
		text string
		kind Kind
	}
	var got []part
	units := utf16.Encode([]rune(line))
	for _, s := range r.Spans {
		got = append(got, part{string(utf16.Decode(units[s.Start:s.End])), s.Kind})
	}
	want := []part{{"tomorrow", KindDate}, {"9am", KindDate}, {"#Work", KindList}, {"p2", KindPriority}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("spans %+v", got)
	}
	// "at" goes with its time; "every ..." is one part.
	r = Parse("Gym every mon and fri at 7am", now, names)
	var texts []string
	units = utf16.Encode([]rune("Gym every mon and fri at 7am"))
	for _, s := range r.Spans {
		texts = append(texts, string(utf16.Decode(units[s.Start:s.End])))
	}
	if strings.Join(texts, "|") != "every mon and fri|at 7am" {
		t.Fatalf("%q", texts)
	}
}

// The clock's zone is the one read in: 9am in Lagos is 08:00 UTC.
func TestZone(t *testing.T) {
	lagos := mustZone("Africa/Lagos")
	r := Parse("x tomorrow 9am", time.Date(2026, 12, 2, 23, 30, 0, 0, lagos), names)
	if !r.Due.Equal(time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC)) {
		t.Fatalf("%v", r.Due)
	}
	// Across the change to summer time, a wall time stays a wall time.
	r = Parse("x every day at 9am", time.Date(2027, 3, 27, 10, 0, 0, 0, london), names)
	if got := r.Due.In(london).Format("2006-01-02 15:04 MST"); got != "2027-03-28 09:00 BST" {
		t.Fatalf("%s", got)
	}
}
