package quickadd

// The readers of dates, times and repeats. Each looks at the words from
// one place and says how many it took (0: none). Words are matched in
// lower case, trailing commas and full stops ignored.
//
// Weekdays: "friday" is the next Friday after today (typed on a Friday, a
// week on: "today" names today); "next friday" is the Friday of next week,
// weeks starting on Monday. A time alone is today's, or tomorrow's once it
// has passed. "at 5" is 05:00 (a 24-hour clock without am or pm).

import (
	"strconv"
	"strings"
	"time"

	"github.com/teambition/rrule-go"
)

var months = map[string]time.Month{
	"jan": 1, "january": 1, "feb": 2, "february": 2, "mar": 3, "march": 3, "apr": 4, "april": 4, "may": 5,
	"jun": 6, "june": 6, "jul": 7, "july": 7, "aug": 8, "august": 8, "sep": 9, "sept": 9, "september": 9,
	"oct": 10, "october": 10, "nov": 11, "november": 11, "dec": 12, "december": 12,
}

var weekdays = map[string]time.Weekday{
	"mon": time.Monday, "monday": time.Monday, "tue": time.Tuesday, "tues": time.Tuesday, "tuesday": time.Tuesday,
	"wed": time.Wednesday, "wednesday": time.Wednesday, "thu": time.Thursday, "thur": time.Thursday, "thurs": time.Thursday,
	"thursday": time.Thursday, "fri": time.Friday, "friday": time.Friday, "sat": time.Saturday, "saturday": time.Saturday,
	"sun": time.Sunday, "sunday": time.Sunday,
}

// key is word i's key, or "" past the end.
func key(ws []word, i int) string {
	if i < len(ws) {
		return ws[i].key
	}
	return ""
}

// readDate reads a day: today, tomorrow, a weekday, next week, in 3 days,
// 5 dec, december 5th 2027, 2026-12-05. Some words carry a time too
// ("tonight").
func readDate(ws []word, i int, now time.Time) (time.Time, *clockTime, int) {
	today := day(now)
	k := key(ws, i)
	switch k {
	case "today", "tod":
		return today, nil, 1
	case "tonight":
		return today, &clockTime{19, 0}, 1
	case "tomorrow", "tmr", "tmrw":
		return today.AddDate(0, 0, 1), nil, 1
	case "this":
		if wd, ok := weekdays[key(ws, i+1)]; ok {
			return after(today, wd), nil, 2
		}
		if key(ws, i+1) == "weekend" {
			return onOrAfter(today, time.Saturday), nil, 2
		}
	case "next":
		n := key(ws, i+1)
		if wd, ok := weekdays[n]; ok {
			monday := today.AddDate(0, 0, 8-isoDay(today))
			return monday.AddDate(0, 0, (int(wd)+6)%7), nil, 2
		}
		switch n {
		case "week":
			return today.AddDate(0, 0, 8-isoDay(today)), nil, 2
		case "month":
			return time.Date(today.Year(), today.Month()+1, 1, 0, 0, 0, 0, today.Location()), nil, 2
		case "year":
			return time.Date(today.Year()+1, 1, 1, 0, 0, 0, 0, today.Location()), nil, 2
		}
	case "in":
		n, unit, took := amount(ws, i+1)
		if took > 0 {
			switch unit {
			case "day", "days":
				return today.AddDate(0, 0, n), nil, 1 + took
			case "week", "weeks":
				return today.AddDate(0, 0, 7*n), nil, 1 + took
			case "month", "months":
				return addMonths(today, n), nil, 1 + took
			case "year", "years":
				return addMonths(today, 12*n), nil, 1 + took
			}
		}
	}
	if wd, ok := weekdays[k]; ok {
		return after(today, wd), nil, 1
	}
	if t, err := time.ParseInLocation("2006-01-02", k, now.Location()); err == nil {
		return t, nil, 1
	}
	if d, m, y, n := readDayMonth(ws, i); n > 0 {
		if y == 0 {
			// The next year that has it: 29 February is not in every one.
			y = today.Year()
			for d > daysInYear(m, y) || time.Date(y, m, d, 0, 0, 0, 0, today.Location()).Before(today) {
				y++
			}
		}
		return time.Date(y, m, d, 0, 0, 0, 0, today.Location()), nil, n
	}
	return time.Time{}, nil, 0
}

// readDayMonth reads "5 dec", "5th of december", "dec 5", "december 5th",
// each with an optional year after it.
func readDayMonth(ws []word, i int) (d int, m time.Month, y int, n int) {
	if dd, ok := dayNumber(key(ws, i)); ok {
		j := i + 1
		if key(ws, j) == "of" {
			j++
		}
		if mm, ok := months[key(ws, j)]; ok && dd <= daysIn(mm) {
			d, m, n = dd, mm, j-i+1
		}
	} else if mm, ok := months[key(ws, i)]; ok {
		if dd, ok := dayNumber(key(ws, i+1)); ok && dd <= daysIn(mm) {
			d, m, n = dd, mm, 2
		}
	}
	if n == 0 {
		return 0, 0, 0, 0
	}
	if yy, err := strconv.Atoi(key(ws, i+n)); err == nil && yy >= 1970 && yy <= 2200 {
		y, n = yy, n+1
		if d > daysInYear(m, y) {
			return 0, 0, 0, 0
		}
	}
	return d, m, y, n
}

// dayNumber reads a day of the month: 5, 5th, 1st, 22nd, 23rd.
func dayNumber(k string) (int, bool) {
	for _, suf := range []string{"st", "nd", "rd", "th"} {
		k = strings.TrimSuffix(k, suf)
	}
	d, err := strconv.Atoi(k)
	if err != nil || d < 1 || d > 31 || len(k) > 2 {
		return 0, false
	}
	return d, true
}

// daysIn is the most days a month can have (February 29).
func daysIn(m time.Month) int {
	return time.Date(2028, m+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func daysInYear(m time.Month, y int) int {
	return time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// isoDay numbers the days Monday 1 to Sunday 7.
func isoDay(t time.Time) int {
	return int(t.Weekday()+6)%7 + 1
}

// after is the first day after d that is the weekday wd.
func after(d time.Time, wd time.Weekday) time.Time {
	n := (int(wd) - int(d.Weekday()) + 7) % 7
	if n == 0 {
		n = 7
	}
	return d.AddDate(0, 0, n)
}

// onOrAfter is d itself when it is the weekday wd, else after.
func onOrAfter(d time.Time, wd time.Weekday) time.Time {
	if d.Weekday() == wd {
		return d
	}
	return after(d, wd)
}

// addMonths adds months, keeping to the last day of a shorter month (31
// January plus one month is 28 or 29 February, not 3 March).
func addMonths(d time.Time, n int) time.Time {
	first := time.Date(d.Year(), d.Month()+time.Month(n), 1, 0, 0, 0, 0, d.Location())
	last := first.AddDate(0, 1, -1).Day()
	return time.Date(first.Year(), first.Month(), min(d.Day(), last), 0, 0, 0, 0, d.Location())
}

// amount reads "3 days", "a week", "an hour": the number and the unit.
func amount(ws []word, i int) (int, string, int) {
	k := key(ws, i)
	n, err := strconv.Atoi(k)
	if k == "a" || k == "an" {
		n, err = 1, nil
	}
	if err != nil || n < 1 || n > 1000 {
		return 0, "", 0
	}
	u := key(ws, i+1)
	switch u {
	case "day", "days", "week", "weeks", "month", "months", "year", "years", "hour", "hours", "hr", "hrs", "minute", "minutes", "min", "mins":
		return n, u, 2
	}
	return 0, "", 0
}

// readMoment reads "in 3 hours", "in 20 minutes", "in an hour": a moment
// from now, to the minute.
func readMoment(ws []word, i int, now time.Time) (time.Time, int) {
	if key(ws, i) != "in" {
		return time.Time{}, 0
	}
	n, unit, took := amount(ws, i+1)
	if took == 0 {
		return time.Time{}, 0
	}
	var d time.Duration
	switch unit {
	case "hour", "hours", "hr", "hrs":
		d = time.Duration(n) * time.Hour
	case "minute", "minutes", "min", "mins":
		d = time.Duration(n) * time.Minute
	default:
		return time.Time{}, 0
	}
	return now.Add(d).Truncate(time.Minute), 1 + took
}

// readClock reads a time of day: 9am, 9:30pm, 9 am, 17:00, noon, morning,
// evening; a bare hour ("at 9") only after "at".
func readClock(ws []word, i int) (clockTime, int) {
	k := key(ws, i)
	switch k {
	case "noon", "midday":
		return clockTime{12, 0}, 1
	case "morning":
		return clockTime{9, 0}, 1
	case "afternoon":
		return clockTime{15, 0}, 1
	case "evening":
		return clockTime{19, 0}, 1
	}
	if c, ok := clockOf(k); ok {
		return c, 1
	}
	// "9 am": a number, then am or pm.
	if m := key(ws, i+1); m == "am" || m == "pm" {
		if c, ok := clockOf(k + m); ok {
			return c, 2
		}
	}
	if i > 0 && ws[i-1].key == "at" {
		if h, err := strconv.Atoi(k); err == nil && h >= 0 && h <= 23 && len(k) <= 2 {
			return clockTime{h, 0}, 1
		}
	}
	return clockTime{}, 0
}

// partOfDay: the word says only about when.
func partOfDay(k string) bool { return k == "morning" || k == "afternoon" || k == "evening" }

// clockOf reads one word as a time: 9am, 9:30pm, 12am (midnight), 17:00,
// 09:05.
func clockOf(k string) (clockTime, bool) {
	ampm := ""
	if strings.HasSuffix(k, "am") || strings.HasSuffix(k, "pm") {
		ampm, k = k[len(k)-2:], k[:len(k)-2]
	}
	h, m := 0, 0
	var err error
	if hh, mm, ok := strings.Cut(k, ":"); ok {
		if len(mm) != 2 {
			return clockTime{}, false
		}
		if h, err = strconv.Atoi(hh); err != nil {
			return clockTime{}, false
		}
		if m, err = strconv.Atoi(mm); err != nil || m > 59 {
			return clockTime{}, false
		}
	} else {
		if ampm == "" || len(k) == 0 || len(k) > 2 {
			return clockTime{}, false // a bare number is not a time
		}
		if h, err = strconv.Atoi(k); err != nil {
			return clockTime{}, false
		}
	}
	switch ampm {
	case "am", "pm":
		if h < 1 || h > 12 {
			return clockTime{}, false
		}
		h %= 12
		if ampm == "pm" {
			h += 12
		}
	default:
		if h > 23 {
			return clockTime{}, false
		}
	}
	return clockTime{h, m}, true
}

// repeat is a repeat rule being read.
type repeat struct {
	freq     rrule.Frequency
	interval int
	byDay    []time.Weekday
	monthDay int
	month    time.Month
}

var freqNames = map[rrule.Frequency]string{rrule.DAILY: "DAILY", rrule.WEEKLY: "WEEKLY", rrule.MONTHLY: "MONTHLY", rrule.YEARLY: "YEARLY"}
var dayCodes = [...]string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}

// String writes the rule as RFC 5545 does.
func (r repeat) String() string {
	parts := []string{"FREQ=" + freqNames[r.freq]}
	if r.interval > 1 {
		parts = append(parts, "INTERVAL="+strconv.Itoa(r.interval))
	}
	if r.month != 0 {
		parts = append(parts, "BYMONTH="+strconv.Itoa(int(r.month)))
	}
	if r.monthDay != 0 {
		parts = append(parts, "BYMONTHDAY="+strconv.Itoa(r.monthDay))
	}
	if len(r.byDay) > 0 {
		var ds []string
		for _, d := range r.byDay {
			ds = append(ds, dayCodes[d])
		}
		parts = append(parts, "BYDAY="+strings.Join(ds, ","))
	}
	return strings.Join(parts, ";")
}

// first is the rule's first date from now: on or after today for a rule
// without a time, after now with one. On weekdays it is the next of them,
// whatever the interval: "every other monday" is counted from next Monday,
// not from today's week.
func (r repeat) first(now time.Time, c *clockTime) (time.Time, bool) {
	start := day(now)
	if c != nil {
		start = time.Date(start.Year(), start.Month(), start.Day(), c.h, c.m, 0, 0, start.Location())
	}
	if len(r.byDay) > 0 {
		r.interval = 1
	}
	opt, err := rrule.StrToROptionInLocation(r.String(), start.Location())
	if err != nil {
		return time.Time{}, false
	}
	opt.Dtstart = start
	rr, err := rrule.NewRRule(*opt)
	if err != nil {
		return time.Time{}, false
	}
	from := start
	if c != nil {
		from = now
	}
	t := rr.After(from, true)
	return t, !t.IsZero()
}

// readRepeat reads daily, weekly, monthly, yearly and every ...: every day,
// every 3 days, every other week, every weekday, every weekend, every mon,
// wed and fri, every 15th, every 5 dec, every month, every year.
func readRepeat(ws []word, i int) (repeat, int) {
	switch key(ws, i) {
	case "daily":
		return repeat{freq: rrule.DAILY}, 1
	case "weekly":
		return repeat{freq: rrule.WEEKLY}, 1
	case "monthly":
		return repeat{freq: rrule.MONTHLY}, 1
	case "yearly", "annually":
		return repeat{freq: rrule.YEARLY}, 1
	case "every":
	default:
		return repeat{}, 0
	}
	j := i + 1
	r := repeat{interval: 1}
	if d, m, y, n := readDayMonth(ws, j); n > 0 && y == 0 {
		// "every 5 dec": a day of each year.
		return repeat{freq: rrule.YEARLY, interval: 1, month: m, monthDay: d}, 1 + n
	}
	if key(ws, j) == "other" {
		r.interval, j = 2, j+1
	} else if n, err := strconv.Atoi(key(ws, j)); err == nil && n >= 1 && n <= 1000 {
		r.interval, j = n, j+1
	}
	k := key(ws, j)
	switch k {
	case "day", "days":
		r.freq = rrule.DAILY
		return r, j - i + 1
	case "week", "weeks":
		r.freq = rrule.WEEKLY
		return r, j - i + 1
	case "month", "months":
		r.freq = rrule.MONTHLY
		return r, j - i + 1
	case "year", "years":
		r.freq = rrule.YEARLY
		return r, j - i + 1
	case "weekday", "weekdays", "workday", "workdays":
		r.freq, r.byDay = rrule.WEEKLY, []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday}
		return r, j - i + 1
	case "weekend", "weekends":
		r.freq, r.byDay = rrule.WEEKLY, []time.Weekday{time.Saturday, time.Sunday}
		return r, j - i + 1
	}
	if _, ok := weekdays[k]; ok {
		// A list of weekdays: "mon, wed and fri".
		r.freq = rrule.WEEKLY
		end := j
		for k := j; k < len(ws); k++ {
			if wd, ok := weekdays[ws[k].key]; ok {
				r.byDay = append(r.byDay, wd)
				end = k
				continue
			}
			if ws[k].key == "and" && k+1 < len(ws) {
				if _, ok := weekdays[ws[k+1].key]; ok {
					continue
				}
			}
			break
		}
		return r, end - i + 1
	}
	if d, ok := dayNumber(k); ok && k != strconv.Itoa(d) {
		// "every 15th": a day of each month (the suffix tells it from
		// "every 2 weeks").
		r.freq, r.monthDay = rrule.MONTHLY, d
		return r, j - i + 1
	}
	return repeat{}, 0
}
