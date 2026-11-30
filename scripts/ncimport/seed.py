"""Fill the throwaway Nextcloud of scripts/test-ncimport.sh with made-up
data for one account: calendars (recurrences, exceptions, attendees,
alarms, attachments, categories), task lists, a subscription, a calendar
and an address book shared with the account by someone else, address
books with photos and groups, notes in categories with a picture and a
star, and a file tree with large and tiny files, odd names, empty
folders, stars, tags, several versions of a file, a folder shared with
the account and one of its own files shared by link.

usage: seed.py NC_URL USER USER_PASSWORD ADMIN ADMIN_PASSWORD WORKDIR
Prints a JSON summary of ids the test needs (tag ids, note ids)."""

import base64
import json
import os
import random
import sys
import time
from concurrent.futures import ThreadPoolExecutor
from xml.sax.saxutils import escape

from web import Server, esc

base, user, upass, admin, apass, work = sys.argv[1:7]
nc = Server(base, user, upass)
ad = Server(base, admin, apass)
rnd = random.Random(35)
DAY = 86400
now = int(time.time())


def crlf(s):
    return s.strip("\n").replace("\n", "\r\n") + "\r\n"


def stamp(t):
    return time.strftime("%Y%m%dT%H%M%SZ", time.gmtime(t))


BERLIN = """BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//seed//EN
BEGIN:VTIMEZONE
TZID:Europe/Berlin
BEGIN:DAYLIGHT
TZOFFSETFROM:+0100
TZOFFSETTO:+0200
TZNAME:CEST
DTSTART:19700329T020000
RRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=-1SU
END:DAYLIGHT
BEGIN:STANDARD
TZOFFSETFROM:+0200
TZOFFSETTO:+0100
TZNAME:CET
DTSTART:19701025T030000
RRULE:FREQ=YEARLY;BYMONTH=10;BYDAY=-1SU
END:STANDARD
END:VTIMEZONE
END:VCALENDAR"""


def mkcalendar(srv, owner, uri, name, color, order, comps, tz=None):
    comp = "".join(f'<c:comp name="{c}"/>' for c in comps)
    tzp = f"<c:calendar-timezone><![CDATA[{crlf(BERLIN)}]]></c:calendar-timezone>" if tz else ""
    body = (f'<?xml version="1.0"?><c:mkcalendar xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" '
            f'xmlns:x="http://apple.com/ns/ical/"><d:set><d:prop><d:displayname>{escape(name)}</d:displayname>'
            f"<x:calendar-color>{color}</x:calendar-color><x:calendar-order>{order}</x:calendar-order>"
            f"<c:supported-calendar-component-set>{comp}</c:supported-calendar-component-set>{tzp}"
            "</d:prop></d:set></c:mkcalendar>")
    st, _, _ = srv.call("MKCALENDAR", f"/remote.php/dav/calendars/{owner}/{uri}/", body, {"Content-Type": "application/xml"},
                        ok=(201, 405))
    if st == 405:  # the Calendar app made it already: set what it is
        srv.call("PROPPATCH", f"/remote.php/dav/calendars/{owner}/{uri}/",
                 body.replace("c:mkcalendar", "d:propertyupdate"), {"Content-Type": "application/xml"})


def put_ics(srv, owner, cal, name, text):
    srv.call("PUT", f"/remote.php/dav/calendars/{owner}/{cal}/{name}", crlf(text), {"Content-Type": "text/calendar"})


def share(srv, path, sharee):
    body = ('<?xml version="1.0"?><oc:share xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><oc:set>'
            f"<d:href>principal:principals/users/{sharee}</d:href><oc:read-write/></oc:set></oc:share>")
    srv.call("POST", path, body, {"Content-Type": "application/xml"})


# ---------------------------------------------------------------- calendars --
mkcalendar(nc, user, "personal", "Personal", "#0082C9", 1, ["VEVENT", "VTODO"])
mkcalendar(nc, user, "work", "Work ünïcode", "#E9322DFF", 2, ["VEVENT"], tz=True)
mkcalendar(nc, user, "chores", "Chores", "#49BB37", 3, ["VTODO"])
mkcalendar(nc, user, "bulk", "Bulk", "#795548", 4, ["VEVENT"])
past, ahead = now - 400 * DAY, now + 30 * DAY
me = f"{user}@example.org"
put_ics(nc, user, "personal", "weekly.ics", f"""BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//seed//EN
BEGIN:VEVENT
UID:weekly-standup-1
DTSTAMP:{stamp(past)}
DTSTART:{stamp(past)}
DURATION:PT30M
SUMMARY:Weekly stand-up
DESCRIPTION:Line one\\nLine two, with a comma\\; and a semicolon
LOCATION:Room 4 – Ward B
CATEGORIES:Work,Meetings
RRULE:FREQ=WEEKLY;COUNT=80
EXDATE:{stamp(past + 7 * DAY)}
ORGANIZER;CN=Nora Cloud:mailto:{me}
ATTENDEE;CN=Bob Builder;PARTSTAT=ACCEPTED;RSVP=TRUE:mailto:bob@example.org
ATTENDEE;CN=Carol;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:carol@example.net
ATTACH:https://example.org/agenda.pdf
BEGIN:VALARM
ACTION:DISPLAY
DESCRIPTION:Stand-up
TRIGGER:-PT10M
END:VALARM
BEGIN:VALARM
ACTION:EMAIL
SUMMARY:Stand-up
DESCRIPTION:Stand-up soon
ATTENDEE:mailto:{me}
TRIGGER:-PT1H
END:VALARM
END:VEVENT
BEGIN:VEVENT
UID:weekly-standup-1
RECURRENCE-ID:{stamp(past + 14 * DAY)}
DTSTAMP:{stamp(past)}
DTSTART:{stamp(past + 14 * DAY + 3600)}
DURATION:PT45M
SUMMARY:Weekly stand-up (moved)
ORGANIZER;CN=Nora Cloud:mailto:{me}
ATTENDEE;CN=Bob Builder;PARTSTAT=ACCEPTED:mailto:bob@example.org
END:VEVENT
END:VCALENDAR""")
put_ics(nc, user, "personal", "ahead.ics", f"""BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//seed//EN
BEGIN:VEVENT
UID:ahead-1
DTSTAMP:{stamp(now)}
DTSTART:{stamp(ahead)}
DTEND:{stamp(ahead + 7200)}
SUMMARY:Planning ahead
ORGANIZER:mailto:{me}
ATTENDEE;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:dave@example.net
BEGIN:VALARM
ACTION:DISPLAY
DESCRIPTION:soon
TRIGGER:-P1D
END:VALARM
END:VEVENT
END:VCALENDAR""")
put_ics(nc, user, "personal", "invited.ics", f"""BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//seed//EN
BEGIN:VEVENT
UID:their-meeting-1
DTSTAMP:{stamp(past)}
DTSTART:{stamp(past + 2 * DAY)}
DURATION:PT1H
SUMMARY:Their meeting
ORGANIZER;CN=Erin:mailto:erin@example.net
ATTENDEE;PARTSTAT=ACCEPTED:mailto:{me}
ATTENDEE;PARTSTAT=ACCEPTED:mailto:erin@example.net
END:VEVENT
END:VCALENDAR""")
put_ics(nc, user, "personal", "allday.ics", """BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//seed//EN
BEGIN:VEVENT
UID:allday-1
DTSTAMP:20250101T000000Z
DTSTART;VALUE=DATE:20250214
DTEND;VALUE=DATE:20250215
SUMMARY:Ünïcødé all-day ☕
RRULE:FREQ=YEARLY
END:VEVENT
END:VCALENDAR""")
put_ics(nc, user, "chores", "passport.ics", f"""BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//seed//EN
BEGIN:VTODO
UID:todo-personal-1
DTSTAMP:{stamp(now)}
SUMMARY:Renew passport
DUE:{stamp(ahead)}
PRIORITY:1
STATUS:NEEDS-ACTION
END:VTODO
END:VCALENDAR""")
put_ics(nc, user, "work", "berlin.ics", f"""{BERLIN.replace("END:VCALENDAR", "")}BEGIN:VEVENT
UID:berlin-1
DTSTAMP:{stamp(now)}
DTSTART;TZID=Europe/Berlin:20260310T090000
DTEND;TZID=Europe/Berlin:20260310T100000
RRULE:FREQ=DAILY;COUNT=5
SUMMARY:Berlin mornings
END:VEVENT
END:VCALENDAR""")
put_ics(nc, user, "chores", "parent.ics", f"""BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//seed//EN
BEGIN:VTODO
UID:chore-parent
DTSTAMP:{stamp(now)}
SUMMARY:Spring clean
DUE;VALUE=DATE:20270301
RRULE:FREQ=YEARLY
CATEGORIES:Home
BEGIN:VALARM
ACTION:DISPLAY
DESCRIPTION:clean
TRIGGER;RELATED=END:-P1D
END:VALARM
END:VTODO
END:VCALENDAR""")
put_ics(nc, user, "chores", "child.ics", f"""BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//seed//EN
BEGIN:VTODO
UID:chore-child
DTSTAMP:{stamp(now)}
SUMMARY:Windows
RELATED-TO;RELTYPE=PARENT:chore-parent
STATUS:COMPLETED
COMPLETED:{stamp(now - DAY)}
PERCENT-COMPLETE:100
END:VTODO
END:VCALENDAR""")


def bulk_event(i):
    t = past + i * 3 * 3600
    put_ics(nc, user, "bulk", f"bulk-{i:04d}.ics", f"""BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//seed//EN
BEGIN:VEVENT
UID:bulk-{i}
DTSTAMP:{stamp(t)}
DTSTART:{stamp(t)}
DURATION:PT1H
SUMMARY:Bulk event {i}
DESCRIPTION:{"x" * rnd.randint(10, 400)}
END:VEVENT
END:VCALENDAR""")


with ThreadPoolExecutor(4) as ex:
    list(ex.map(bulk_event, range(400)))

# A subscription (an address on the internet that is never fetched here).
nc.call("MKCOL", f"/remote.php/dav/calendars/{user}/holidays/",
        '<?xml version="1.0"?><d:mkcol xmlns:d="DAV:" xmlns:cs="http://calendarserver.org/ns/" '
        'xmlns:x="http://apple.com/ns/ical/"><d:set><d:prop><d:resourcetype><d:collection/><cs:subscribed/>'
        "</d:resourcetype><d:displayname>Holidays</d:displayname><cs:source><d:href>"
        "https://calendar.example.org/holidays.ics</d:href></cs:source><x:refreshrate>P1D</x:refreshrate>"
        "<x:calendar-color>#00AA00</x:calendar-color></d:prop></d:set></d:mkcol>",
        {"Content-Type": "application/xml"})

# Someone else's calendar, shared with the account: never copied.
mkcalendar(ad, admin, "team", "Admin's team", "#FF00FF", 9, ["VEVENT"])
put_ics(ad, admin, "team", "t.ics", f"""BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//seed//EN
BEGIN:VEVENT
UID:team-1
DTSTAMP:{stamp(now)}
DTSTART:{stamp(ahead)}
DURATION:PT1H
SUMMARY:Not Nora's
END:VEVENT
END:VCALENDAR""")
share(ad, f"/remote.php/dav/calendars/{admin}/team/", user)

# -------------------------------------------------------------- contacts --
PHOTO = base64.b64encode(bytes.fromhex(
    "89504e470d0a1a0a0000000d4948445200000001000000010806000000"
    "1f15c4890000000d49444154789c6360f8cfc0000003010100c9fe92ef0000000049454e44ae426082")).decode()


def mkbook(srv, owner, uri, name):
    srv.call("MKCOL", f"/remote.php/dav/addressbooks/users/{owner}/{uri}/",
             '<?xml version="1.0"?><d:mkcol xmlns:d="DAV:" xmlns:card="urn:ietf:params:xml:ns:carddav">'
             "<d:set><d:prop><d:resourcetype><d:collection/><card:addressbook/></d:resourcetype>"
             f"<d:displayname>{escape(name)}</d:displayname></d:prop></d:set></d:mkcol>",
             {"Content-Type": "application/xml"}, ok=(201, 405))


def put_vcf(srv, owner, book, name, text):
    srv.call("PUT", f"/remote.php/dav/addressbooks/users/{owner}/{book}/{name}", crlf(text),
             {"Content-Type": "text/vcard"})


existing = [h for h, _ in nc.propfind(f"/remote.php/dav/addressbooks/users/{user}/", "<d:resourcetype/>")]
if not any(h.rstrip("/").endswith("/contacts") for h in existing):
    mkbook(nc, user, "contacts", "Contacts")
mkbook(nc, user, "friends", "Friends & Family")
put_vcf(nc, user, "contacts", "ada.vcf", f"""BEGIN:VCARD
VERSION:3.0
UID:contact-ada
FN:Ada Lovelace
N:Lovelace;Ada;;;
EMAIL;TYPE=HOME:ada@example.org
EMAIL;TYPE=WORK:ada@work.example.org
TEL;TYPE=CELL:+44 20 7946 0000
BDAY:1815-12-10
CATEGORIES:Science,Friends
PHOTO;ENCODING=b;TYPE=PNG:{PHOTO}
NOTE:First programmer\\, really.
END:VCARD""")
put_vcf(nc, user, "contacts", "chidi.vcf", """BEGIN:VCARD
VERSION:4.0
UID:contact-chidi
FN:Chídí Ọ̀kọ́ńkwọ́
N:Ọ̀kọ́ńkwọ́;Chídí;;;
EMAIL:chidi@example.ng
ADR;TYPE=home:;;12 Lagos Road;Ibadan;;200001;Nigeria
CATEGORIES:Family
END:VCARD""")
put_vcf(nc, user, "friends", "group.vcf", """BEGIN:VCARD
VERSION:3.0
UID:group-book-club
FN:Book club
N:Book club;;;;
X-ADDRESSBOOKSERVER-KIND:group
X-ADDRESSBOOKSERVER-MEMBER:urn:uuid:contact-ada
END:VCARD""")


def bulk_contact(i):
    put_vcf(nc, user, "friends", f"bulk-{i:04d}.vcf", f"""BEGIN:VCARD
VERSION:3.0
UID:bulk-contact-{i}
FN:Person {i}
N:{i};Person;;;
EMAIL:person{i}@example.org
CATEGORIES:Bulk
END:VCARD""")


with ThreadPoolExecutor(4) as ex:
    list(ex.map(bulk_contact, range(300)))
mkbook(ad, admin, "adminbook", "Admin's book")
put_vcf(ad, admin, "adminbook", "x.vcf", "BEGIN:VCARD\nVERSION:3.0\nUID:admin-x\nFN:Not Nora's\nEND:VCARD")
share(ad, f"/remote.php/dav/addressbooks/users/{admin}/adminbook/", user)

# ----------------------------------------------------------------- notes --
notes = {}
for title, cat, fav, content in [
    ("Shopping", "", False, "# Shopping\n\n- milk\n- bread\n"),
    ("Ward round", "Work", True, "# Ward round\n\nCheck **bed 4**.\n"),
    ("Project plan", "Work/Projects", False, "# Project plan\n\n1. one\n2. two\n"),
    ("Ünïcødé note ☕", "Personal", False, "# Ünïcødé note ☕\n\nČau.\n"),
]:
    n = nc.json("POST", "/index.php/apps/notes/api/v1/notes",
                {"title": title, "category": cat, "content": content, "favorite": fav, "modified": past + len(notes) * DAY})
    notes[title] = n["id"]
# A picture beside a note, as the Notes app stores one, and linked from it.
wid = notes["Ward round"]
nc.call("MKCOL", f"/remote.php/dav/files/{user}/Notes/Work/.attachments.{wid}", ok=(201, 405))
nc.put_file(f"/remote.php/dav/files/{user}/Notes/Work/.attachments.{wid}/scan.png", base64.b64decode(PHOTO))
nc.json("PUT", f"/index.php/apps/notes/api/v1/notes/{wid}",
        {"content": f"# Ward round\n\nCheck **bed 4**.\n\n![scan](.attachments.{wid}/scan.png)\n", "modified": past + 5 * DAY})

# ----------------------------------------------------------------- files --
F = f"/remote.php/dav/files/{user}"


def mkcol(p):
    nc.call("MKCOL", F + esc(p), ok=(201, 405))


for d in ["/Documents", "/Documents/Empty Folder", "/Documents/Deep", "/Documents/Deep/a", "/Documents/Deep/a/b",
          "/Photos", "/Photos/Empty too", "/Bulk", "/Private"]:
    mkcol(d)
nc.put_file(F + esc("/Documents/Deep/a/b/deep.txt"), b"deep down\n", mtime=past)
odd = ["ünïcødé ñame.txt", "with space & #hash %percent.txt", "semi;colon,comma's (1).txt", "L" * 236 + ".txt"]
for i, name in enumerate(odd):
    nc.put_file(F + esc("/Documents/" + name), f"odd {i}\n".encode(), mtime=past + i * 60)
# Several versions: each upload over the last keeps it as a version.
for i, t in enumerate([past, past + 30 * DAY, past + 60 * DAY]):
    nc.put_file(F + esc("/Documents/report.txt"), f"report draft {i + 1}\n".encode() * (i + 1), mtime=t)
    time.sleep(1.1)
nc.put_file(F + esc("/Photos/zero.txt"), b"", mtime=past)
nc.put_file(F + esc("/Photos/one.txt"), b"1", mtime=past)
big = os.path.join(work, "big.bin")
with open(big, "wb") as f:
    for _ in range(150):
        f.write(os.urandom(1 << 20))
nc.put_file(F + esc("/Photos/big.bin"), big, mtime=past)
os.remove(big)


def bulk_file(i):
    nc.put_file(F + esc(f"/Bulk/file-{i:04d}.txt"), os.urandom(rnd.randint(200, 8000)), mtime=past + i)


with ThreadPoolExecutor(4) as ex:
    list(ex.map(bulk_file, range(1000)))
nc.put_file(F + "/toplevel.txt", b"a file at the top\n", mtime=past)

# Stars.
for p in ["/Documents/report.txt", "/Photos"]:
    nc.call("PROPPATCH", F + esc(p),
            '<?xml version="1.0"?><d:propertyupdate xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><d:set><d:prop>'
            "<oc:favorite>1</oc:favorite></d:prop></d:set></d:propertyupdate>", {"Content-Type": "application/xml"})


def fileid(p):
    (_, props), = nc.propfind(F + esc(p), "<oc:fileid/>", 0)
    return props["{http://owncloud.org/ns}fileid"].text


# Collaborative tags, made by the admin, put on by the account.
tags = {}
for name in ["Project X", "Invoices"]:
    _, _, h = ad.call("POST", "/remote.php/dav/systemtags/",
                      json.dumps({"name": name, "userVisible": True, "userAssignable": True, "canAssign": True}),
                      {"Content-Type": "application/json"})
    tags[name] = h["Content-Location"].rstrip("/").split("/")[-1]
for p, names in [("/Documents/report.txt", ["Project X", "Invoices"]), ("/Photos/big.bin", ["Project X"]),
                 ("/Documents/Deep", ["Invoices"])]:
    for name in names:
        nc.call("PUT", f"/remote.php/dav/systemtags-relations/files/{fileid(p)}/{tags[name]}")

# A folder shared with the account, and one of its files shared by link.
ad.call("MKCOL", f"/remote.php/dav/files/{admin}/AdminShared", ok=(201, 405))
ad.put_file(f"/remote.php/dav/files/{admin}/AdminShared/theirs.txt", b"admin's file\n")
ad.call("POST", "/ocs/v2.php/apps/files_sharing/api/v1/shares", "path=/AdminShared&shareType=0&shareWith=" + user,
        {"Content-Type": "application/x-www-form-urlencoded"})
nc.call("POST", "/ocs/v2.php/apps/files_sharing/api/v1/shares", "path=/Documents/report.txt&shareType=3",
        {"Content-Type": "application/x-www-form-urlencoded"})

# End-to-end encryption on /Private, when the app is there.
e2ee = False
# The app answers only its own clients (the desktop client's agent here).
st, _, _ = nc.call("PUT", f"/ocs/v2.php/apps/end_to_end_encryption/api/v1/encrypted/{fileid('/Private')}", ok=None,
                   headers={"User-Agent": "Mozilla/5.0 (Linux) mirall/3.15.0"})
e2ee = st in (200,)

print(json.dumps({"notes": notes, "tags": tags, "e2ee": e2ee}))
