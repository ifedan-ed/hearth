package appointments

// Who is looking at a public page: the zone times are shown in, and what
// their browser's language says about clocks and weeks.

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/text/language"

	"hearth/internal/pim"
)

// Regions that write 3:30 pm, and those whose week starts on Sunday or
// Saturday (CLDR's supplemental data); everywhere else 15:30 and Monday.
const (
	twelveHour = " AE AG AL AR AS AU BB BD BH BM BN BO BS BT CA CL CO CR CU CY DJ DM DO DZ EC EG ER ET FJ FM GD GH GM GR GT GU GY HK HN IN IQ" +
		" JM JO KH KI KN KP KR KW KY LB LC LR LS LY MH MO MP MR MW MX MY NA NI NZ OM PA PE PG PH PK PR PS PW PY QA SA SB SD SG SL SO SS SV SY SZ" +
		" TC TD TN TO TT TW US UY VC VE VG VI VU WS YE ZM "
	sundayFirst = " AG AS BD BR BS BT BW BZ CA CO DM DO ET GT GU HK HN ID IL IN IS JM JP KE KH KR LA MH MM MO MT MX MZ NI NP PA PE PH PK PR PT PY" +
		" SA SG SV TH TT TW US VE VI WS YE ZA ZW "
	saturdayFirst = " AF BH DJ DZ EG IQ IR JO KW LY OM QA SD SY "
)

// visitor is who is looking: their zone and how they read a clock.
type visitor struct {
	loc *time.Location
	// fixed: the address names the zone, so it is the visitor's own (the
	// script put it there, or they chose it).
	fixed  bool
	twelve bool
	// weekStart is the first day of their weeks.
	weekStart time.Weekday
	// region is the country their browser's language names ("en-GB"),
	// "" when it names none.
	region string
}

func visitorOf(r *http.Request, fallback string) visitor {
	v := visitor{loc: zoneOf(fallback)}
	if q := r.URL.Query(); q.Has("tz") {
		v.fixed = true
		if l := pim.LoadZone(q.Get("tz")); l != nil {
			v.loc = l
		}
	}
	v.read(r.Header.Get("Accept-Language"))
	return v
}

// read takes the clock, the week and the region from the browser's first
// language.
func (v *visitor) read(accept string) {
	v.weekStart = time.Monday
	tags, _, err := language.ParseAcceptLanguage(accept)
	if err != nil || len(tags) == 0 || tags[0] == language.Und {
		return
	}
	base, _ := tags[0].Base()
	region, sure := tags[0].Region()
	if sure == language.Exact {
		v.region = region.String()
	}
	in := func(list string) bool { return strings.Contains(list, " "+region.String()+" ") }
	// Canada's French writes 15 h 30.
	v.twelve = in(twelveHour) && !(base.String() == "fr" && region.String() == "CA")
	switch {
	case in(sundayFirst):
		v.weekStart = time.Sunday
	case in(saturdayFirst):
		v.weekStart = time.Saturday
	}
}

// phoneCountry is the country a phone number most likely belongs to: of
// the visitor's own zone, else of their language. "" when neither says:
// en-US is what browsers send when nobody chose a language, so it is not
// taken for a country. Only what the list starts at: a number typed with
// + never uses it.
func (v visitor) phoneCountry() string {
	if v.fixed {
		if c := zoneCountry[v.loc.String()]; c != "" {
			return c
		}
	}
	if _, ok := byCode[v.region]; ok && v.region != "US" {
		return v.region
	}
	return ""
}

// midnight is the start of a day in the visitor's zone.
func (v visitor) midnight(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, v.loc)
}

// repeatedClock reports whether a second instant has the same local time,
// including in places whose clocks change by half an hour.
func repeatedClock(t time.Time) bool {
	_, here := t.Zone()
	for _, delta := range []time.Duration{-24 * time.Hour, 24 * time.Hour} {
		_, other := t.Add(delta).Zone()
		if here != other {
			_, at := t.Add(time.Duration(here-other) * time.Second).Zone()
			if at == other {
				return true
			}
		}
	}
	return false
}

func (v visitor) clock(t time.Time, offset bool) string {
	t = t.In(v.loc)
	layout := "15:04"
	if v.twelve {
		layout = "3:04 pm"
	}
	if offset {
		layout += " UTC-07:00"
	}
	return t.Format(layout)
}

// slot is a start time on the picker, which names the zone once. A
// compact numeric offset distinguishes repeated starts without crowding
// narrow buttons.
func (v visitor) slot(t time.Time) string {
	t = t.In(v.loc)
	label := v.clock(t, false)
	if repeatedClock(t) {
		label += t.Format(" -07:00")
	}
	return label
}

// span is a meeting's time in words, in the visitor's zone.
func (v visitor) span(start, end time.Time) string {
	start, end = start.In(v.loc), end.In(v.loc)
	_, first := start.Zone()
	_, last := end.Zone()
	offset := first != last || repeatedClock(start) || repeatedClock(end)
	const date = "Monday 2 January 2006, "
	endDay := ""
	if start.Year() != end.Year() || start.YearDay() != end.YearDay() {
		endDay = end.Format(date)
	}
	return start.Format(date) + v.clock(start, offset) + " – " + endDay + v.clock(end, offset)
}

// zoneName is the zone as people read it.
func (v visitor) zoneName() string { return strings.ReplaceAll(v.loc.String(), "_", " ") }

// when is span with the zone named, for a page about one meeting.
func (v visitor) when(start, end time.Time) string {
	return v.span(start, end) + " (" + v.zoneName() + ")"
}

// shown is when for the page: a time never breaks before its am or pm.
func (v visitor) shown(start, end time.Time) string {
	return strings.NewReplacer(" am", "\u00a0am", " pm", "\u00a0pm").Replace(v.when(start, end))
}

// with adds the visitor's zone to a page's address.
func (v visitor) with(path string, q url.Values) string {
	if q == nil {
		q = url.Values{}
	}
	q.Set("tz", v.loc.String())
	return path + "?" + q.Encode()
}
