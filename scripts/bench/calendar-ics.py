#!/usr/bin/env python3
"""Make the calendar the speed benchmark loads into both the reference server and
Hearth: a realistic working calendar around the week of 2026-12-07 in
Europe/Berlin (meetings, repeating stand-ups and one-to-ones, all-day and
multi-day events, a few with attendees). Deterministic (seeded).

    calendar-ics.py OUT_DIR     writes OUT_DIR/<uid>.ics, one per event,
                                and OUT_DIR/all.ics with every event
"""
import os, random, sys
from datetime import date, datetime, timedelta

TZ = """BEGIN:VTIMEZONE\r
TZID:Europe/Berlin\r
BEGIN:DAYLIGHT\r
TZOFFSETFROM:+0100\r
TZOFFSETTO:+0200\r
TZNAME:CEST\r
DTSTART:19700329T020000\r
RRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=-1SU\r
END:DAYLIGHT\r
BEGIN:STANDARD\r
TZOFFSETFROM:+0200\r
TZOFFSETTO:+0100\r
TZNAME:CET\r
DTSTART:19701025T030000\r
RRULE:FREQ=YEARLY;BYMONTH=10;BYDAY=-1SU\r
END:STANDARD\r
END:VTIMEZONE\r
"""

def main(out):
    os.makedirs(out, exist_ok=True)
    rnd = random.Random(7)
    titles = ["Project sync", "Design review", "Budget call", "Customer demo", "Planning", "Retro", "Interview",
              "Lunch", "Doctor", "Training", "Board prep", "1:1", "Ops review", "Hiring panel", "Workshop"]
    places = ["Room 4", "Room 2", "Canteen", "Online", "", "", "Main office"]
    events = []
    n = 0
    def ev(body):
        nonlocal n
        n += 1
        uid = f"bench-{n:04d}@hearth.test"
        events.append((uid, f"BEGIN:VEVENT\r\nUID:{uid}\r\nDTSTAMP:20261101T000000Z\r\n{body}END:VEVENT\r\n"))
    # Repeating: a daily stand-up, weekly 1:1s and a monthly review.
    ev("DTSTART;TZID=Europe/Berlin:20260907T091500\r\nDTEND;TZID=Europe/Berlin:20260907T093000\r\nRRULE:FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR\r\nSUMMARY:Stand-up\r\n")
    for i, d in enumerate(["MO", "TU", "WE", "TH"]):
        ev(f"DTSTART;TZID=Europe/Berlin:202609{7+i:02d}T{14+i}0000\r\nDTEND;TZID=Europe/Berlin:202609{7+i:02d}T{14+i}3000\r\nRRULE:FREQ=WEEKLY;BYDAY={d}\r\nSUMMARY:1:1 with team member {i+1}\r\n")
    ev("DTSTART;TZID=Europe/Berlin:20260901T100000\r\nDTEND;TZID=Europe/Berlin:20260901T113000\r\nRRULE:FREQ=MONTHLY;BYDAY=1TU\r\nSUMMARY:Monthly review\r\n")
    # One-off meetings, Sept 2026 to Feb 2027, about 3 a working day.
    d = date(2026, 9, 1)
    while d < date(2027, 3, 1):
        if d.weekday() < 5:
            for _ in range(rnd.choice([1, 2, 3, 3, 4])):
                h = rnd.choice([8, 9, 10, 11, 13, 14, 15, 16, 17])
                m = rnd.choice([0, 0, 30])
                length = rnd.choice([30, 45, 60, 60, 90, 120])
                s = datetime(d.year, d.month, d.day, h, m)
                e = s + timedelta(minutes=length)
                place = rnd.choice(places)
                att = ""
                if rnd.random() < 0.25:
                    att = "ORGANIZER;CN=Bench:mailto:bench@hearth.test\r\nATTENDEE;CN=Grace;PARTSTAT=ACCEPTED:mailto:grace@example.org\r\nATTENDEE;CN=Alan;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:alan@example.org\r\n"
                ev(f"DTSTART;TZID=Europe/Berlin:{s:%Y%m%dT%H%M%S}\r\nDTEND;TZID=Europe/Berlin:{e:%Y%m%dT%H%M%S}\r\nSUMMARY:{rnd.choice(titles)}\r\n"
                   + (f"LOCATION:{place}\r\n" if place else "") + att)
        d += timedelta(days=1)
    # All-day and multi-day.
    for s, days, title in [(date(2026, 12, 9), 3, "Conference"), (date(2026, 12, 24), 3, "Christmas"), (date(2026, 10, 12), 5, "Holiday"),
                           (date(2026, 11, 20), 1, "Team day"), (date(2027, 1, 1), 1, "New Year")]:
        ev(f"DTSTART;VALUE=DATE:{s:%Y%m%d}\r\nDTEND;VALUE=DATE:{s + timedelta(days=days):%Y%m%d}\r\nSUMMARY:{title}\r\n")
    head = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Hearth//Bench//EN\r\n"
    with open(os.path.join(out, "all.ics"), "w", newline="") as f:
        f.write(head + TZ + "".join(b for _, b in events) + "END:VCALENDAR\r\n")
    for uid, b in events:
        with open(os.path.join(out, uid.split("@")[0] + ".ics"), "w", newline="") as f:
            f.write(head + TZ + b + "END:VCALENDAR\r\n")
    print(len(events), "events")

if __name__ == "__main__":
    main(sys.argv[1])
