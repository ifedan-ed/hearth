package pim

// A zone known only by its VTIMEZONE (Outlook's "Customized Time Zone",
// a name of a program's own): the zone of the world that changes its
// clocks at the same moments, by as much. Go has no zone made from rules,
// and with a real zone the event can also be edited and shown by name.

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-ical"
	"github.com/teambition/rrule-go"
)

// zonesByChanges are the common zones by their clock changes in a year.
var zonesByChanges = sync.OnceValue(func() (out struct {
	year  int
	names map[string]string
}) {
	out.year, out.names = time.Now().Year(), map[string]string{}
	for _, name := range CommonZones() {
		l, err := time.LoadLocation(name)
		if err != nil {
			continue
		}
		var changes []string
		for _, t := range transitions(l, out.year) {
			changes = append(changes, change(t.at, t.to))
		}
		if k := changesKey(changes); k != "" && out.names[k] == "" {
			out.names[k] = name
		}
	}
	return out
})

func change(at time.Time, to int) string { return fmt.Sprintf("%d %d", at.Unix(), to) }

func changesKey(changes []string) string {
	slices.Sort(changes)
	return strings.Join(changes, ",")
}

// zoneByRules is the zone with a VTIMEZONE's clock changes this year; for
// a block without any, the zone of its one offset in whole hours. nil when
// there is none.
func zoneByRules(tz *ical.Component) *time.Location {
	known := zonesByChanges()
	jan := time.Date(known.year, 1, 1, 0, 0, 0, 0, time.UTC)
	var changes []string
	offsets := map[int]bool{}
	for _, sub := range tz.Children {
		start, from, to := sub.Props.Get(ical.PropDateTimeStart), sub.Props.Get(ical.PropTimezoneOffsetFrom), sub.Props.Get(ical.PropTimezoneOffsetTo)
		if start == nil || from == nil || to == nil {
			return nil
		}
		wall, err := time.Parse(fmtDateTime, start.Value)
		before, ok1 := parseOffset(from.Value)
		after, ok2 := parseOffset(to.Value)
		if err != nil || !ok1 || !ok2 {
			return nil
		}
		offsets[after] = true
		if p := sub.Props.Get(ical.PropRecurrenceRule); p != nil {
			opt, err := rrule.StrToROption(p.Value)
			if err != nil || opt.Freq != rrule.YEARLY || opt.Interval > 1 || inTables(opt) != nil {
				return nil
			}
			// From this year: Outlook's rules start in 1601, further back
			// than the rule's reader counts.
			if wall.Year() < known.year {
				month, day := wall.Month(), wall.Day()
				if len(opt.Bymonth) > 0 {
					month, day = time.January, 1
				}
				wall = time.Date(known.year, month, day, wall.Hour(), wall.Minute(), wall.Second(), 0, time.UTC)
			}
			opt.Dtstart = wall
			r, err := rrule.NewRRule(*opt)
			if err != nil {
				return nil
			}
			wall = r.After(jan, true)
		}
		if wall.Year() == known.year && before != after {
			changes = append(changes, change(wall.Add(-time.Duration(before)*time.Second), after))
		}
	}
	name := known.names[changesKey(changes)]
	if len(offsets) == 1 {
		for off := range offsets {
			if off%3600 == 0 {
				name = fmt.Sprintf("Etc/GMT%+d", -off/3600)
			}
		}
	}
	if name == "" {
		return nil
	}
	return LoadZone(name)
}
