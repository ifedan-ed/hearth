#!/usr/bin/env python3
"""Real CalDAV and CardDAV clients against a server, scripted.

Run inside the client container (scripts/test-dav-clients.sh builds it:
python caldav 3.7.0, vdirsyncer 0.21.0, requests). Each check prints PASS or
FAIL with what it proves; the exit status says whether all passed.

    clients.py BASE_URL LOGINS_JSON [hearth|reference]

LOGINS_JSON holds {"ada": {"user", "password", "email"}, "bob": ...}; on
the reference server (scripts/lib/reference-server.sh) only "ada" is needed (the free/busy checks then skip bob).

The four parts:
  1. caldav (python): the library many tools use: discovery, calendars,
     events with recurrence, tasks, search with expansion, sync, free/busy.
  2. vdirsyncer: a real two-way sync of a calendar and an address book with
     a local folder, changes both ways and deletions.
  3. DAVx5's request sequence, request by request (its order and bodies, as
     DAVx5 4.x sends them), for CalDAV and CardDAV.
  4. Thunderbird's request sequence (its CalDAV provider and its built-in
     CardDAV address books, as Thunderbird 128 sends them).
Parts 3 and 4 replay the apps' requests; they are not the apps themselves.
"""
import datetime as dt
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import traceback
import uuid
from urllib.parse import urljoin, urlparse

import requests

BASE, LOGINS = sys.argv[1].rstrip("/"), json.load(open(sys.argv[2]))
SERVER = sys.argv[3] if len(sys.argv) > 3 else "hearth"
ADA = LOGINS["ada"]
BOB = LOGINS.get("bob")
results = []


def check(name, fn):
    """Run one check and record it."""
    try:
        fn()
        results.append((name, True, ""))
        print("PASS", name, flush=True)
    except Exception as e:  # noqa: BLE001 - every failure is a result
        results.append((name, False, str(e)))
        print("FAIL", name, "-", e, flush=True)
        traceback.print_exc(limit=3)


def ok(cond, msg):
    if not cond:
        raise AssertionError(msg)


def uid():
    return "test-" + uuid.uuid4().hex


def vevent(u, start, summary, extra=""):
    return ("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//clients.py//EN\r\nBEGIN:VEVENT\r\n"
            f"UID:{u}\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:{start}\r\nDURATION:PT1H\r\nSUMMARY:{summary}\r\n{extra}"
            "END:VEVENT\r\nEND:VCALENDAR\r\n")


def vcard(u, fn, mail):
    return f"BEGIN:VCARD\r\nVERSION:3.0\r\nUID:{u}\r\nFN:{fn}\r\nN:{fn};;;;\r\nEMAIL:{mail}\r\nEND:VCARD\r\n"


# ---------------------------------------------------------------- caldav --

def part_caldav():
    import caldav

    client = caldav.DAVClient(url=BASE + "/remote.php/dav/", username=ADA["user"], password=ADA["password"])
    state = {}

    def discover():
        p = client.principal()
        cals = p.calendars()
        ok(len(cals) >= 1, "no calendars found")
        state["p"] = p
        home = str(p.calendar_home_set.url)
        ok(home.rstrip("/").endswith("/calendars/" + ADA["user"]), "calendar home " + home)

    def make_calendar():
        cid = "libtest-" + uuid.uuid4().hex[:6]
        c = state["p"].make_calendar(name="Library test", cal_id=cid, supported_calendar_component_set=["VEVENT", "VTODO"])
        state["cal"] = c
        names = [x.get_display_name() for x in state["p"].calendars()]
        ok("Library test" in names, f"new calendar not listed: {names}")

    def recurring_and_expand():
        c = state["cal"]
        c.save_event(vevent(uid(), "20261102T090000Z", "Weekly", "RRULE:FREQ=WEEKLY;COUNT=5\r\n"))
        c.save_event(vevent(uid(), "20261103T120000Z", "One-off"))
        found = c.search(start=dt.datetime(2026, 11, 1, tzinfo=dt.timezone.utc), end=dt.datetime(2026, 11, 20, tzinfo=dt.timezone.utc),
                         event=True, expand=True)
        summaries = sorted(str(e.icalendar_component.get("summary")) for e in found)
        ok(summaries == ["One-off", "Weekly", "Weekly", "Weekly"], f"expanded search gave {summaries}")

    def todo():
        c = state["cal"]
        c.save_todo(summary="Write report", due=dt.datetime(2026, 12, 1, 17, 0, tzinfo=dt.timezone.utc), uid=uid())
        todos = c.todos()
        ok(any(str(t.icalendar_component.get("summary")) == "Write report" for t in todos), "task not found")

    def edit():
        c = state["cal"]
        e = [x for x in c.events() if str(x.icalendar_component.get("summary")) == "One-off"][0]
        e.icalendar_component["summary"] = "One-off (edited)"
        e.save()
        again = c.event_by_uid(str(e.icalendar_component["uid"]))
        ok(str(again.icalendar_component["summary"]) == "One-off (edited)", "edit not kept")

    def sync():
        c = state["cal"]
        coll = c.objects_by_sync_token(load_objects=True)
        before = len(list(coll))
        c.save_event(vevent(uid(), "20261210T090000Z", "After first sync"))
        updated, deleted = coll.sync()
        ok(len(list(updated)) == 1 and len(list(deleted)) == 0, f"sync gave {len(list(updated))} updated, {len(list(deleted))} deleted")
        ok(len(list(coll)) == before + 1, "sync collection did not grow")
        victim = [x for x in c.events() if str(x.icalendar_component.get("summary")) == "After first sync"][0]
        victim.delete()
        updated, deleted = coll.sync()
        ok(len(list(deleted)) == 1, "deletion not seen by sync")

    def freebusy():
        if not BOB:
            raise AssertionError("skipped: no second account on this server")
        bc = caldav.DAVClient(url=BASE + "/remote.php/dav/", username=BOB["user"], password=BOB["password"])
        bc.principal().calendars()[0].save_event(vevent(uid(), "20261215T100000Z", "Bob busy"))
        fb = state["p"].freebusy_request(dt.datetime(2026, 12, 15, tzinfo=dt.timezone.utc), dt.datetime(2026, 12, 16, tzinfo=dt.timezone.utc),
                                         [state["p"].get_vcal_address().__class__("mailto:" + BOB["email"])])
        ok(not fb["errors"], f"errors: {fb['errors']}")
        raw = str(fb["mailto:" + BOB["email"]].data)
        ok("FREEBUSY" in raw and "20261215T100000Z" in raw, f"bob's busy time missing: {raw[:300]}")

    def cleanup():
        state["cal"].delete()
        names = [x.get_display_name() for x in state["p"].calendars()]
        ok("Library test" not in names, "calendar not deleted")

    for n, f in [("discovery", discover), ("make a calendar", make_calendar), ("recurring event, expanded search", recurring_and_expand),
                 ("task", todo), ("edit an event", edit), ("sync by token", sync), ("free/busy of another person", freebusy),
                 ("delete the calendar", cleanup)]:
        check("caldav lib: " + n, f)


# ------------------------------------------------------------ vdirsyncer --

def vdirsyncer_setup(work):
    """Write a vdirsyncer config syncing ada's calendars and address books
    with folders under work; returns a function that runs vdirsyncer."""
    pwfile = os.path.join(work, "pw")
    with open(pwfile, "w") as f:
        f.write(ADA["password"])
    cfg = os.path.join(work, "config")
    with open(cfg, "w") as f:
        f.write(f"""[general]
status_path = "{work}/status/"

[pair cal]
a = "cal_local"
b = "cal_remote"
collections = ["from b"]
conflict_resolution = "b wins"

[storage cal_local]
type = "filesystem"
path = "{work}/cal/"
fileext = ".ics"

[storage cal_remote]
type = "caldav"
url = "{BASE}/remote.php/dav/"
username = "{ADA['user']}"
password.fetch = ["command", "cat", "{pwfile}"]

[pair card]
a = "card_local"
b = "card_remote"
collections = ["from b"]
conflict_resolution = "b wins"

[storage card_local]
type = "filesystem"
path = "{work}/card/"
fileext = ".vcf"

[storage card_remote]
type = "carddav"
url = "{BASE}/remote.php/dav/"
username = "{ADA['user']}"
password.fetch = ["command", "cat", "{pwfile}"]
""")

    def run(*args):
        r = subprocess.run(["vdirsyncer", "-c", cfg, *args], capture_output=True, text=True, input="y\n" * 20)
        if r.returncode != 0:
            raise AssertionError(f"vdirsyncer {' '.join(args)} failed: {r.stderr[-800:]}")
        return r.stderr + r.stdout
    return run


def part_vdirsyncer():
    work = tempfile.mkdtemp()
    run = vdirsyncer_setup(work)
    s = requests.Session()
    s.auth = (ADA["user"], ADA["password"])
    cal = f"{BASE}/remote.php/dav/calendars/{ADA['user']}/personal/"
    book = f"{BASE}/remote.php/dav/addressbooks/users/{ADA['user']}/contacts/"
    u1, u2, c1, c2 = uid(), uid(), uid(), uid()

    def down():
        s.put(cal + u1 + ".ics", data=vevent(u1, "20261201T090000Z", "From the server"), headers={"Content-Type": "text/calendar"}).raise_for_status()
        s.put(book + c1 + ".vcf", data=vcard(c1, "Server Person", "server@example.org"), headers={"Content-Type": "text/vcard"}).raise_for_status()
        run("discover")
        run("sync")
        files = subprocess.run(["grep", "-rl", "From the server", work + "/cal"], capture_output=True, text=True).stdout
        ok(files.strip() != "", "server event not synced down")
        files = subprocess.run(["grep", "-rl", "Server Person", work + "/card"], capture_output=True, text=True).stdout
        ok(files.strip() != "", "server contact not synced down")

    def up():
        caldir = [d for d in os.listdir(work + "/cal") if d.startswith("personal")][0]
        bookdir = [d for d in os.listdir(work + "/card") if d.startswith("contacts")][0]
        with open(f"{work}/cal/{caldir}/{u2}.ics", "w") as f:
            f.write(vevent(u2, "20261202T090000Z", "From the laptop"))
        with open(f"{work}/card/{bookdir}/{c2}.vcf", "w") as f:
            f.write(vcard(c2, "Laptop Person", "laptop@example.org"))
        run("sync")
        r = s.request("REPORT", cal, headers={"Depth": "1", "Content-Type": "application/xml"}, data=f"""<c:calendar-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">
            <d:prop><c:calendar-data/></d:prop><c:filter><c:comp-filter name="VCALENDAR"><c:comp-filter name="VEVENT">
            <c:prop-filter name="UID"><c:text-match collation="i;octet">{u2}</c:text-match></c:prop-filter></c:comp-filter></c:comp-filter></c:filter></c:calendar-query>""")
        ok("From the laptop" in r.text, "local event not synced up")
        r = s.request("REPORT", book, headers={"Depth": "1", "Content-Type": "application/xml"}, data="""<a:addressbook-query xmlns:d="DAV:" xmlns:a="urn:ietf:params:xml:ns:carddav">
            <d:prop><a:address-data/></d:prop><a:filter><a:prop-filter name="FN"><a:text-match>Laptop Person</a:text-match></a:prop-filter></a:filter></a:addressbook-query>""")
        ok("laptop@example.org" in r.text, "local contact not synced up")

    def change_and_delete():
        caldir = [d for d in os.listdir(work + "/cal") if d.startswith("personal")][0]
        p = [os.path.join(work, "cal", caldir, f) for f in os.listdir(os.path.join(work, "cal", caldir))
             if "From the laptop" in open(os.path.join(work, "cal", caldir, f)).read()][0]
        with open(p) as f:
            text = f.read()
        with open(p, "w") as f:
            f.write(text.replace("From the laptop", "Changed on the laptop"))
        # And delete the server-made event on the server.
        s.delete(cal + u1 + ".ics").raise_for_status()
        run("sync")
        r = s.request("REPORT", cal, headers={"Depth": "1"}, data="""<c:calendar-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">
            <d:prop><c:calendar-data/></d:prop><c:filter><c:comp-filter name="VCALENDAR"/></c:filter></c:calendar-query>""")
        ok("Changed on the laptop" in r.text, "local change not synced up")
        left = subprocess.run(["grep", "-rl", "From the server", work + "/cal"], capture_output=True, text=True).stdout
        ok(left.strip() == "", "server deletion not synced down")

    for n, f in [("down: server to folder", down), ("up: folder to server", up), ("changes and deletions both ways", change_and_delete)]:
        check("vdirsyncer: " + n, f)
    shutil.rmtree(work, ignore_errors=True)


# ----------------------------------------------------- DAVx5's sequence --

def xml_hrefs(text, tag="d:href"):
    return re.findall(r"<(?:\w+:)?href>([^<]+)</(?:\w+:)?href>", text)


def prop(text, local):
    m = re.search(r"<(?:\w+:)?" + local + r"[^>]*>(.*?)</(?:\w+:)?" + local + ">", text, re.S)
    return m.group(1) if m else None


def propfind_follow(s, url, depth, body):
    """PROPFIND that follows redirects keeping the method and body, as
    okhttp (DAVx5) and Thunderbird do; requests itself drops the body."""
    for _ in range(5):
        r = s.request("PROPFIND", url, headers={"Depth": str(depth), "Content-Type": "application/xml; charset=utf-8"}, data=body,
                      allow_redirects=False)
        if r.status_code in (301, 302, 307, 308):
            url = urljoin(url, r.headers["Location"])
            continue
        r.url = url
        return r
    raise AssertionError("too many redirects")


def part_davx5():
    s = requests.Session()
    s.auth = (ADA["user"], ADA["password"])
    s.headers["User-Agent"] = "DAVx5/4.4.3-ose (2024/11/03; dav4jvm; okhttp/4.12.0) Android/14"
    st = {}

    def pf(url, depth, body):
        r = propfind_follow(s, url, depth, body)
        ok(r.status_code == 207, f"PROPFIND {url}: {r.status_code} {r.text[:300]}")
        return r

    def find():
        # Service discovery: the well-known address, then the principal.
        r = pf(BASE + "/.well-known/caldav", 0, '<propfind xmlns="DAV:"><prop><current-user-principal/></prop></propfind>')
        principal = urljoin(r.url, prop(prop(r.text, "current-user-principal"), "href"))
        r = pf(principal, 0, '<propfind xmlns="DAV:" xmlns:CAL="urn:ietf:params:xml:ns:caldav" xmlns:CARD="urn:ietf:params:xml:ns:carddav">'
               '<prop><CAL:calendar-home-set/><CAL:calendar-user-address-set/><CARD:addressbook-home-set/><displayname/><group-membership/></prop></propfind>')
        st["calhome"] = urljoin(principal, prop(prop(r.text, "calendar-home-set"), "href"))
        st["bookhome"] = urljoin(principal, prop(prop(r.text, "addressbook-home-set"), "href"))
        ok("mailto:" in (prop(r.text, "calendar-user-address-set") or ""), "no calendar-user-address-set")

    def homes():
        body = ('<propfind xmlns="DAV:" xmlns:CAL="urn:ietf:params:xml:ns:caldav" xmlns:CS="http://calendarserver.org/ns/" xmlns:A="http://apple.com/ns/ical/">'
                '<prop><resourcetype/><displayname/><owner/><current-user-privilege-set/><CAL:calendar-description/><A:calendar-color/>'
                '<CAL:calendar-timezone/><CAL:supported-calendar-component-set/><CS:source/></prop></propfind>')
        r = pf(st["calhome"], 1, body)
        cals = [h for h in re.findall(r"<d:response>(.*?)</d:response>", r.text, re.S) if "calendar/>" in h]
        ok(len(cals) >= 1, "no calendar in home")
        personal = [c for c in cals if "/personal/" in c]
        st["cal"] = urljoin(st["calhome"], xml_hrefs(personal[0] if personal else cals[0])[0])
        r = pf(st["bookhome"], 1, '<propfind xmlns="DAV:" xmlns:CARD="urn:ietf:params:xml:ns:carddav"><prop><resourcetype/><displayname/>'
               '<owner/><current-user-privilege-set/><CARD:addressbook-description/></prop></propfind>')
        books = [h for h in re.findall(r"<d:response>(.*?)</d:response>", r.text, re.S) if "addressbook/>" in h]
        ok(len(books) >= 1, "no address book in home")
        st["book"] = urljoin(st["bookhome"], xml_hrefs(books[0])[0])

    def sync_kind(coll, ext, ctype, data_tag, mget, make):
        r = pf(coll, 0, '<propfind xmlns="DAV:" xmlns:CS="http://calendarserver.org/ns/"><prop><CS:getctag/><sync-token/><supported-report-set/></prop></propfind>')
        ok("sync-collection" in r.text, "sync-collection not offered")
        ctag0 = prop(r.text, "getctag")
        rep = lambda tok: s.request("REPORT", coll, headers={"Depth": "0", "Content-Type": "application/xml; charset=utf-8"},  # noqa: E731
                                    data=f'<sync-collection xmlns="DAV:"><sync-token>{tok}</sync-token><sync-level>1</sync-level>'
                                         '<prop><getetag/></prop></sync-collection>')
        r = rep("")
        ok(r.status_code == 207, f"initial sync {r.status_code}")
        tok = prop(r.text, "sync-token")
        name = uid()
        url = coll + name + ext
        r = s.put(url, data=make(name), headers={"Content-Type": ctype, "If-None-Match": "*"})
        ok(r.status_code == 201, f"create {r.status_code} {r.text[:200]}")
        r2 = pf(coll, 0, '<propfind xmlns="DAV:" xmlns:CS="http://calendarserver.org/ns/"><prop><CS:getctag/></prop></propfind>')
        ok(prop(r2.text, "getctag") != ctag0, "ctag did not change")
        r = rep(tok)
        hrefs = xml_hrefs(r.text)
        ok(any(h.endswith(name + ext) for h in hrefs), "new item not in incremental sync")
        tok = prop(r.text, "sync-token")
        ns, tag = data_tag
        mbody = f'<X:{mget} xmlns="DAV:" xmlns:X="{ns}"><prop><getetag/><X:{tag}/></prop><href>{urlparse(url).path}</href></X:{mget}>'
        r = s.request("REPORT", coll, headers={"Depth": "0", "Content-Type": "application/xml; charset=utf-8"}, data=mbody)
        ok(r.status_code == 207 and name in r.text, f"multiget: {r.status_code} {r.text[:300]}")
        etag = prop(r.text, "getetag").replace("&#34;", '"').replace("&quot;", '"')
        r = s.put(url, data=make(name).replace("Item", "Item 2"), headers={"Content-Type": ctype, "If-Match": etag})
        ok(r.status_code == 204, f"update {r.status_code}")
        r = s.put(url, data=make(name), headers={"Content-Type": ctype, "If-Match": etag})
        ok(r.status_code == 412, f"stale update {r.status_code}")
        r = s.delete(url)
        ok(r.status_code == 204, f"delete {r.status_code}")
        r = rep(tok)
        ok(re.search(re.escape(name + ext) + r"</d:href>\s*<d:status>HTTP/1.1 404", r.text) is not None or "404" in r.text, "deletion not in sync")

    for n, f in [("discovery (well-known, principal, homes)", find), ("home listings", homes),
                 ("calendar: sync-collection, PUT If-None-Match, multiget, If-Match, delete",
                  lambda: sync_kind(st["cal"], ".ics", "text/calendar; charset=utf-8", ("urn:ietf:params:xml:ns:caldav", "calendar-data"),
                                    "calendar-multiget", lambda n: vevent(n, "20261205T090000Z", "Item"))),
                 ("contacts: sync-collection, PUT If-None-Match, multiget, If-Match, delete",
                  lambda: sync_kind(st["book"], ".vcf", "text/vcard; charset=utf-8", ("urn:ietf:params:xml:ns:carddav", "address-data"),
                                    "addressbook-multiget", lambda n: vcard(n, "Item Person", "item@example.org").replace("Item Person", "Item")))]:
        check("DAVx5 sequence: " + n, f)


# ------------------------------------------------- Thunderbird's sequence --

def part_thunderbird():
    s = requests.Session()
    s.auth = (ADA["user"], ADA["password"])
    s.headers["User-Agent"] = "Mozilla/5.0 (X11; Linux x86_64; rv:128.0) Gecko/20100101 Thunderbird/128.5.0"
    cal = f"{BASE}/remote.php/dav/calendars/{ADA['user']}/personal/"
    book = f"{BASE}/remote.php/dav/addressbooks/users/{ADA['user']}/contacts/"
    st = {}

    def resource_check():
        r = s.options(cal)
        ok("calendar-access" in r.headers.get("DAV", ""), "DAV header lacks calendar-access")
        r = s.request("PROPFIND", cal, headers={"Depth": "0", "Content-Type": "text/xml; charset=utf-8"},
                      data='<?xml version="1.0" encoding="UTF-8"?><D:propfind xmlns:D="DAV:" xmlns:CS="http://calendarserver.org/ns/" xmlns:C="urn:ietf:params:xml:ns:caldav">'
                           '<D:prop><D:resourcetype/><D:owner/><D:current-user-principal/><D:current-user-privilege-set/><D:supported-report-set/>'
                           '<C:supported-calendar-component-set/><CS:getctag/></D:prop></D:propfind>')
        ok(r.status_code == 207 and "calendar/>" in r.text and "getctag>" in r.text, f"resource check {r.status_code}")
        principal = urljoin(cal, prop(prop(r.text, "current-user-principal"), "href"))
        r = s.request("PROPFIND", principal, headers={"Depth": "0", "Content-Type": "text/xml; charset=utf-8"},
                      data='<?xml version="1.0" encoding="UTF-8"?><D:propfind xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">'
                           '<D:prop><C:calendar-home-set/><C:calendar-user-address-set/><C:schedule-inbox-URL/><C:schedule-outbox-URL/></D:prop></D:propfind>')
        ok(r.status_code == 207 and "outbox" in r.text, "principal lacks scheduling addresses")
        st["outbox"] = urljoin(principal, prop(prop(r.text, "schedule-outbox-URL"), "href"))

    def calendar_sync():
        u = uid()
        r = s.put(cal + u + ".ics", data=vevent(u, "20261208T090000Z", "Thunderbird event"),
                  headers={"Content-Type": "text/calendar; charset=utf-8", "If-None-Match": "*"})
        ok(r.status_code == 201, f"PUT {r.status_code}")
        # Thunderbird's fallback: a Depth 1 PROPFIND of etags, then multiget.
        r = s.request("PROPFIND", cal, headers={"Depth": "1", "Content-Type": "text/xml; charset=utf-8"},
                      data='<?xml version="1.0" encoding="UTF-8"?><D:propfind xmlns:D="DAV:"><D:prop><D:getcontenttype/><D:resourcetype/><D:getetag/></D:prop></D:propfind>')
        ok(r.status_code == 207 and u + ".ics" in r.text and "component=vevent" in r.text, "item missing from etag listing")
        # Its time-range query for the visible weeks.
        r = s.request("REPORT", cal, headers={"Depth": "1", "Content-Type": "text/xml; charset=utf-8"},
                      data='<?xml version="1.0" encoding="UTF-8"?><C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">'
                           '<D:prop><D:getetag/></D:prop><C:filter><C:comp-filter name="VCALENDAR"><C:comp-filter name="VEVENT">'
                           '<C:time-range start="20261207T000000Z" end="20261214T000000Z"/></C:comp-filter></C:comp-filter></C:filter></C:calendar-query>')
        ok(u + ".ics" in r.text, "time-range query missed the event")
        r = s.request("REPORT", cal, headers={"Depth": "1", "Content-Type": "text/xml; charset=utf-8"},
                      data=f'<?xml version="1.0" encoding="UTF-8"?><C:calendar-multiget xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">'
                           f'<D:prop><D:getetag/><C:calendar-data/></D:prop><D:href>{urlparse(cal).path}{u}.ics</D:href></C:calendar-multiget>')
        ok("Thunderbird event" in r.text, "multiget lacks data")
        s.delete(cal + u + ".ics").raise_for_status()

    def freebusy():
        if not BOB:
            raise AssertionError("skipped: no second account on this server")
        body = ("BEGIN:VCALENDAR\r\nPRODID:-//Mozilla.org/NONSGML Mozilla Calendar V1.1//EN\r\nVERSION:2.0\r\nMETHOD:REQUEST\r\nBEGIN:VFREEBUSY\r\n"
                f"DTSTAMP:20261201T000000Z\r\nORGANIZER:mailto:{ADA['email']}\r\nDTSTART:20261215T000000Z\r\nDTEND:20261216T000000Z\r\n"
                f"UID:{uid()}\r\nATTENDEE;PARTSTAT=NEEDS-ACTION;ROLE=REQ-PARTICIPANT;CUTYPE=INDIVIDUAL:mailto:{BOB['email']}\r\n"
                "END:VFREEBUSY\r\nEND:VCALENDAR\r\n")
        r = s.post(st["outbox"], data=body, headers={"Content-Type": "text/calendar; charset=utf-8", "Originator": "mailto:" + ADA["email"],
                                                    "Recipient": "mailto:" + BOB["email"]})
        ok(r.status_code == 200 and "2.0;Success" in r.text, f"free/busy {r.status_code} {r.text[:300]}")

    def carddav():
        r = propfind_follow(s, BASE + "/.well-known/carddav", 0, '<propfind xmlns="DAV:"><prop><current-user-principal/></prop></propfind>')
        ok(r.status_code == 207, f"well-known carddav {r.status_code}")
        principal = urljoin(r.url, prop(prop(r.text, "current-user-principal"), "href"))
        r = s.request("PROPFIND", principal, headers={"Depth": "0", "Content-Type": "text/xml"},
                      data='<propfind xmlns="DAV:" xmlns:card="urn:ietf:params:xml:ns:carddav"><prop><card:addressbook-home-set/></prop></propfind>')
        home = urljoin(principal, prop(prop(r.text, "addressbook-home-set"), "href"))
        r = s.request("PROPFIND", home, headers={"Depth": "1", "Content-Type": "text/xml"},
                      data='<propfind xmlns="DAV:" xmlns:cs="http://calendarserver.org/ns/"><prop><resourcetype/><displayname/><cs:getctag/><sync-token/></prop></propfind>')
        ok("addressbook/>" in r.text, "no address book listed")
        u = uid()
        r = s.put(book + u + ".vcf", data=vcard(u, "Thunderbird Contact", "tb@example.org"), headers={"Content-Type": "text/vcard; charset=utf-8", "If-None-Match": "*"})
        ok(r.status_code == 201, f"PUT {r.status_code}")
        r = s.request("REPORT", book, headers={"Depth": "1", "Content-Type": "text/xml"},
                      data='<sync-collection xmlns="DAV:"><sync-token/><sync-level>1</sync-level><prop><getetag/><getcontenttype/></prop></sync-collection>')
        ok(u + ".vcf" in r.text, "contact not in sync")
        r = s.request("REPORT", book, headers={"Depth": "1", "Content-Type": "text/xml"},
                      data=f'<card:addressbook-multiget xmlns="DAV:" xmlns:card="urn:ietf:params:xml:ns:carddav"><prop><getetag/><card:address-data/></prop>'
                           f'<href>{urlparse(book).path}{u}.vcf</href></card:addressbook-multiget>')
        ok("Thunderbird Contact" in r.text, "multiget lacks the card")
        s.delete(book + u + ".vcf").raise_for_status()

    for n, f in [("calendar resource and principal checks", resource_check), ("calendar: PUT, etag listing, time range, multiget", calendar_sync),
                 ("free/busy through the outbox", freebusy), ("address book: discovery, sync, multiget", carddav)]:
        check("Thunderbird sequence: " + n, f)


# ------------------------------------------------------------ scheduling --

def part_scheduling():
    """Implicit scheduling (RFC 6638) as clients use it: the organizer's
    client PUTs an event with attendees; the server delivers it to a local
    attendee's inbox and calendar; the attendee's client PUTs their answer
    and the organizer's copy shows it."""
    if not BOB:
        check("scheduling: invite a local attendee", lambda: (_ for _ in ()).throw(AssertionError("skipped: no second account")))
        return
    a, b = requests.Session(), requests.Session()
    a.auth, b.auth = (ADA["user"], ADA["password"]), (BOB["user"], BOB["password"])
    acal = f"{BASE}/remote.php/dav/calendars/{ADA['user']}/personal/"
    bcal = f"{BASE}/remote.php/dav/calendars/{BOB['user']}/personal/"
    binbox = f"{BASE}/remote.php/dav/calendars/{BOB['user']}/inbox/"
    u = uid()
    st = {}
    body = ("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//clients.py//EN\r\nBEGIN:VEVENT\r\n"
            f"UID:{u}\r\nDTSTAMP:20261101T000000Z\r\nDTSTART:20261218T100000Z\r\nDTEND:20261218T110000Z\r\nSUMMARY:Planning meeting\r\n"
            f"ORGANIZER;CN=Ada:mailto:{ADA['email']}\r\n"
            f"ATTENDEE;CN=Ada;PARTSTAT=ACCEPTED;ROLE=CHAIR:mailto:{ADA['email']}\r\n"
            f"ATTENDEE;CN=Bob;PARTSTAT=NEEDS-ACTION;ROLE=REQ-PARTICIPANT;RSVP=TRUE:mailto:{BOB['email']}\r\n"
            "END:VEVENT\r\nEND:VCALENDAR\r\n")

    def by_uid(sess, cal):
        r = sess.request("REPORT", cal, headers={"Depth": "1", "Content-Type": "application/xml"}, data=f"""<c:calendar-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">
            <d:prop><d:getetag/><c:calendar-data/></d:prop><c:filter><c:comp-filter name="VCALENDAR"><c:comp-filter name="VEVENT">
            <c:prop-filter name="UID"><c:text-match collation="i;octet">{u}</c:text-match></c:prop-filter></c:comp-filter></c:comp-filter></c:filter></c:calendar-query>""")
        hrefs = [h for h in xml_hrefs(r.text) if h.endswith(".ics")]
        if not hrefs:
            return hrefs, "", ""
        g = sess.get(urljoin(cal, hrefs[0]))
        return hrefs, g.text, g.headers.get("ETag", "")

    def invite():
        r = a.put(acal + u + ".ics", data=body, headers={"Content-Type": "text/calendar; charset=utf-8", "If-None-Match": "*"})
        ok(r.status_code == 201, f"organizer PUT {r.status_code} {r.text[:200]}")
        r = b.request("PROPFIND", binbox, headers={"Depth": "1"}, data='<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop><c:calendar-data/></d:prop></d:propfind>')
        ok("METHOD:REQUEST" in r.text and u in r.text, "the invitation is not in the attendee's inbox")
        hrefs, data, tag = by_uid(b, bcal)
        ok(len(hrefs) == 1 and "Planning meeting" in data, "the event is not in the attendee's calendar")
        st["href"], st["data"], st["tag"] = hrefs[0], data, tag

    def answer():
        url = urljoin(bcal, st["href"])
        accepted = re.sub(r"(ATTENDEE[^\n]*?)PARTSTAT=NEEDS-ACTION([^\n]*mailto:" + re.escape(BOB["email"]) + ")", r"\1PARTSTAT=ACCEPTED\2",
                          st["data"].replace("\r\n ", ""))
        ok("PARTSTAT=ACCEPTED" in accepted.split(BOB["email"])[0].splitlines()[-1], "could not write the answer")
        r = b.put(url, data=accepted, headers={"Content-Type": "text/calendar; charset=utf-8", "If-Match": st["tag"]})
        ok(r.status_code in (201, 204), f"attendee PUT {r.status_code} {r.text[-400:]}")
        _, data, _ = by_uid(a, acal)
        line = [l for l in data.replace("\r\n ", "").splitlines() if BOB["email"] in l and l.startswith("ATTENDEE")]
        ok(line and "PARTSTAT=ACCEPTED" in line[0], f"organizer's copy lacks the answer: {line}")
        st["accepted"] = accepted

    def attendee_may_not_edit():
        url = urljoin(bcal, st["href"])
        _, _, tag = by_uid(b, bcal)
        r = b.put(url, data=st["accepted"].replace("Planning meeting", "Bob's meeting now"),
                  headers={"Content-Type": "text/calendar; charset=utf-8", "If-Match": tag})
        ok(r.status_code == 403, f"attendee edit {r.status_code}")
        if SERVER == "hearth":
            ok("allowed-attendee-scheduling-object-change" in r.text, "wrong precondition: " + r.text[:300])

    def cancel():
        r = a.delete(acal + u + ".ics")
        ok(r.status_code == 204, f"delete {r.status_code}")
        hrefs, data, _ = by_uid(b, bcal)
        ok(not hrefs or "STATUS:CANCELLED" in data, "the attendee's copy was not cancelled")

    for n, f in [("invitation reaches a local attendee's inbox and calendar", invite), ("the attendee's answer reaches the organizer", answer),
                 ("an attendee may change only their answer", attendee_may_not_edit), ("deleting cancels it for the attendee", cancel)]:
        check("scheduling: " + n, f)


# ------------------------------------------ web app edits, synced by DAV --

def part_web():
    """Changes made through the API Hearth's web app uses (a contact
    edited, a task with a subtask made), then picked up by vdirsyncer and
    by DAVx5's sync-collection and multiget. Hearth only."""
    if SERVER != "hearth":
        return
    api = requests.Session()
    api.auth = (ADA["user"], ADA["password"])
    api.headers["Origin"] = BASE
    API = BASE + "/api/v1"
    dav = requests.Session()
    dav.auth = (ADA["user"], ADA["password"])
    book = f"{BASE}/remote.php/dav/addressbooks/users/{ADA['user']}/contacts/"
    cal = f"{BASE}/remote.php/dav/calendars/{ADA['user']}/personal/"
    work = tempfile.mkdtemp()
    run = vdirsyncer_setup(work)
    st = {}

    def sync_token(coll):
        r = dav.request("REPORT", coll, headers={"Depth": "1", "Content-Type": "application/xml"},
                        data='<sync-collection xmlns="DAV:"><sync-token/><sync-level>1</sync-level><prop><getetag/></prop></sync-collection>')
        return prop(r.text, "sync-token")

    def contact_edit():
        c = uid()
        dav.put(book + c + ".vcf", data=vcard(c, "Before Edit", "before@example.org"), headers={"Content-Type": "text/vcard"}).raise_for_status()
        run("discover")
        run("sync")
        tok = sync_token(book)
        books = api.get(API + "/pim/collections", params={"kind": "addressbook"}).json()["collections"]
        bid = [b["id"] for b in books if b["uri"] == "contacts"][0]
        cur = api.get(f"{API}/contacts/{bid}/{c}.vcf")
        ok(cur.status_code == 200, f"web read {cur.status_code} {cur.text[:200]}")
        contact = cur.json()
        contact["fn"] = "After Edit"
        contact["name"] = {**contact.get("name", {}), "given": "After", "family": "Edit"}
        contact["emails"] = [{"type": "work", "value": "after@example.org"}]
        r = api.put(f"{API}/contacts/{bid}/{c}.vcf", json={"etag": contact["etag"], "contact": contact})
        ok(r.status_code == 200, f"web edit {r.status_code} {r.text[:300]}")
        run("sync")
        local = subprocess.run(["grep", "-rl", "after@example.org", work + "/card"], capture_output=True, text=True).stdout
        ok(local.strip() != "", "vdirsyncer did not bring the web edit down")
        r = dav.request("REPORT", book, headers={"Depth": "1", "Content-Type": "application/xml"},
                        data=f'<sync-collection xmlns="DAV:"><sync-token>{tok}</sync-token><sync-level>1</sync-level><prop><getetag/></prop></sync-collection>')
        ok(c + ".vcf" in r.text, "DAVx5's sync-collection missed the web edit")
        r = dav.request("REPORT", book, headers={"Depth": "1", "Content-Type": "application/xml"},
                        data=f'<a:addressbook-multiget xmlns="DAV:" xmlns:a="urn:ietf:params:xml:ns:carddav"><prop><getetag/><a:address-data/></prop>'
                             f'<href>{urlparse(book).path}{c}.vcf</href></a:addressbook-multiget>')
        ok("After Edit" in r.text and "after@example.org" in r.text, "multiget lacks the web edit")

    def task_tree():
        lists = api.get(API + "/tasks/lists").json()["lists"]
        lid = [l_["id"] for l_ in lists if l_["uri"] == "personal"][0]
        parent = api.post(API + "/tasks", json={"list": lid, "task": {"summary": "Move house", "due": "2026-12-20"}})
        ok(parent.status_code == 201, f"web task {parent.status_code} {parent.text[:200]}")
        p = parent.json()
        child = api.post(API + "/tasks", json={"list": lid, "task": {"summary": "Book the van", "parent": p["uid"]}})
        ok(child.status_code == 201, f"web subtask {child.status_code} {child.text[:200]}")
        ch = child.json()
        st["child"] = ch
        r = dav.get(cal + ch["uri"])
        ok("RELATED-TO" in r.text and p["uid"] in r.text, "the subtask's RELATED-TO is not in its DAV copy")
        run("sync")
        local = [os.path.join(dp, f) for dp, _, fs in os.walk(work + "/cal") for f in fs if "Book the van" in open(os.path.join(dp, f)).read()]
        ok(len(local) == 1 and p["uid"] in open(local[0]).read(), "vdirsyncer did not bring the subtask with its parent link")
        # Done on the laptop, synced up, seen by the web app.
        text = open(local[0]).read()
        text = text.replace("STATUS:NEEDS-ACTION", "STATUS:COMPLETED") if "STATUS:" in text else text.replace("END:VTODO", "STATUS:COMPLETED\r\nEND:VTODO")
        text = text.replace("END:VTODO", "COMPLETED:20261201T120000Z\r\nPERCENT-COMPLETE:100\r\nEND:VTODO", 1) if "COMPLETED:" not in text else text
        with open(local[0], "w") as f:
            f.write(text)
        run("sync")
        r = api.get(f"{API}/tasks/{lid}/{ch['uri']}")
        ok(r.status_code == 200 and r.json()["status"] == "COMPLETED", f"the web app does not see it done: {r.text[:200]}")

    for n, f in [("a contact edited in the web app reaches vdirsyncer and DAVx5's sync", contact_edit),
                 ("a task with a subtask (RELATED-TO) made in the web app, synced both ways", task_tree)]:
        check("web app + DAV: " + n, f)
    shutil.rmtree(work, ignore_errors=True)


for part in (part_caldav, part_vdirsyncer, part_davx5, part_thunderbird, part_scheduling, part_web):
    part()

passed = sum(1 for _, good, _ in results if good)
print(f"\n{SERVER}: {passed} of {len(results)} checks passed")
for n, good, why in results:
    if not good:
        print(f"  failed: {n}: {why}")
sys.exit(0 if passed == len(results) else 1)
