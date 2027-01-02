package pim

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// moveRule is a series' rule after its first event moved from one day to
// another: a rule that names the day itself names the new one, or the
// series would stay on the old days (a weekly event on Mondays moved to
// Tuesday). Weekly days all move alike, as the series' exceptions do; a
// day of the month or a weekday of it moves when it is the first event's
// own. The last day (UNTIL) moves along, or the series would lose its last
// event or gain one. Any other rule stays as it is.
func moveRule(rule string, before, after time.Time) string {
	by := int(wallClock(after).Truncate(24*time.Hour).Sub(wallClock(before).Truncate(24*time.Hour)) / (24 * time.Hour))
	if by == 0 {
		return rule
	}
	parts := strings.Split(rule, ";")
	at := func(name string) int {
		return slices.IndexFunc(parts, func(p string) bool { return strings.HasPrefix(strings.ToUpper(p), name+"=") })
	}
	value := func(name string) string {
		if i := at(name); i >= 0 {
			return strings.ToUpper(parts[i][len(name)+1:])
		}
		return ""
	}
	set := func(name, v string) {
		if i := at(name); i >= 0 {
			parts[i] = name + "=" + v
		} else {
			parts = append(parts, name+"="+v)
		}
	}
	// A rule that names no day at all follows its first event.
	follows := !strings.Contains(";"+strings.ToUpper(rule), ";BY")
	switch freq := value("FREQ"); {
	case follows:
	case freq == "WEEKLY":
		if value("BYDAY") == "" {
			return rule
		}
		days := strings.Split(value("BYDAY"), ",")
		for i, d := range days {
			if days[i] = laterWeekday(d, by); days[i] == "" {
				return rule
			}
		}
		// Every second week and the like counts weeks from WKST: it moves
		// along, or days could change their week.
		if n := value("INTERVAL"); n != "" && n != "1" {
			first := value("WKST")
			if first == "" {
				first = "MO"
			}
			if first = laterWeekday(first, by); first == "" {
				return rule
			}
			set("WKST", first)
		}
		set("BYDAY", strings.Join(days, ","))
	case freq == "MONTHLY" || freq == "YEARLY":
		if m := value("BYMONTH"); m != "" && m != strconv.Itoa(int(before.Month())) {
			return rule
		}
		day, wd := value("BYMONTHDAY"), value("BYDAY")
		switch {
		case day == strconv.Itoa(before.Day()) && wd == "":
			set("BYMONTHDAY", strconv.Itoa(after.Day()))
		case day == "" && wd != "" && slices.Contains(weekdayOfMonth(before), wd):
			// The last one stays the last one where it can.
			names := weekdayOfMonth(after)
			if strings.HasPrefix(wd, "-") {
				set("BYDAY", names[len(names)-1])
			} else {
				set("BYDAY", names[0])
			}
		default:
			return rule
		}
		if value("BYMONTH") != "" {
			set("BYMONTH", strconv.Itoa(int(after.Month())))
		}
	default:
		return rule
	}
	if until := value("UNTIL"); until != "" {
		set("UNTIL", laterUntil(until, by, after.Location()))
	}
	return strings.Join(parts, ";")
}

// laterUntil is an UNTIL by days later, at the same time of day in loc; one
// that cannot be read stays.
func laterUntil(until string, by int, loc *time.Location) string {
	for _, form := range []string{fmtDate, fmtDateTime, fmtUTC} {
		if t, err := time.Parse(form, until); err == nil {
			if form == fmtUTC {
				t = t.In(loc)
			}
			t = t.AddDate(0, 0, by)
			if form == fmtUTC {
				t = t.UTC()
			}
			if t.Year() > 9999 {
				return until
			}
			return t.Format(form)
		}
	}
	return until
}

// laterWeekday is the weekday by days later ("MO", 1: "TU"), "" for
// anything but a plain weekday.
func laterWeekday(day string, by int) string {
	i := slices.Index(weekdays[:], day)
	if i < 0 {
		return ""
	}
	return weekdays[((i+by)%7+7)%7]
}

// weekdayOfMonth is a day as a rule names it: "2TU", and "-1TU" too when
// it is the month's last.
func weekdayOfMonth(t time.Time) []string {
	wd := weekdays[t.Weekday()]
	out := []string{strconv.Itoa((t.Day()-1)/7+1) + wd}
	if t.AddDate(0, 0, 7).Month() != t.Month() {
		out = append(out, "-1"+wd)
	}
	return out
}
