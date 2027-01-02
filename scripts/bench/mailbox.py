#!/usr/bin/env python3
"""Fill a throwaway mailbox for the mail speed comparison (docs/features.md, "Mail").

  mailbox.py <jmap base URL> <user:password> [count]

Writes `count` (default 300) generated messages into the account's Inbox
with JMAP Email/import, the same mailbox every app in the comparison then
opens. Fixed seed, so every run gets the same mail:

- conversations of two to five messages (Message-ID, In-Reply-To and
  References, "Re:" subjects), about half the mail;
- HTML newsletters with a table layout, inline styles and a text
  alternative;
- plain notes, a tenth with an attachment (a small PDF or PNG);
- dates spread over the last 60 days, a quarter unread;
- and two fixed messages the speed test opens: the newest, "Your booking
  LOS-LHR is confirmed", and one five days old, "Report cards for Year 4"
  (the subjects Tidings' own speed test used).

Only the standard library; run with python3 -I. Never point it at a real
mailbox: it adds 300 messages.
"""
import base64
import email.utils
import json
import random
import sys
import time
import urllib.request
from email.message import EmailMessage

BASE, CRED = sys.argv[1].rstrip("/"), sys.argv[2]
COUNT = int(sys.argv[3]) if len(sys.argv) > 3 else 300
USER, PASS = CRED.split(":", 1)
AUTH = "Basic " + base64.b64encode(f"{USER}:{PASS}".encode()).decode()
rnd = random.Random(20261123)

PEOPLE = [("Ada Okafor", "ada@partner.example"), ("Ben Fischer", "ben@supplier.example"), ("Chiamaka Eze", "chiamaka@clinic.example"),
          ("Dmitri Volkov", "dmitri@uni.example"), ("Elena Rossi", "elena@agency.example"), ("Femi Adeyemi", "femi@bank.example"),
          ("Grace Lee", "grace@school.example"), ("Hugo Martin", "hugo@hotel.example"), ("Ifeoma Nwosu", "ifeoma@ngo.example"),
          ("Jonas Berg", "jonas@studio.example")]
TOPICS = ["Quarterly report", "Ward rota for December", "Invoice 4471", "Conference travel", "Grant application draft",
          "Board meeting minutes", "Lab results follow-up", "Website redesign", "Holiday cover", "Contract renewal",
          "Research ethics form", "Team lunch", "Budget review", "New starter onboarding", "Server maintenance window"]
LISTS = [("The Weekly Brief", "news@brief.example"), ("Clinic Digest", "digest@clinic-news.example"), ("Travel Deals", "offers@travel.example")]
WORDS = ("please find the notes from today below and let me know if anything needs changing before we send it on to the "
         "rest of the team we agreed to move the deadline to next week so there is time for one more round of comments "
         "the figures look better than last quarter although costs went up in two places").split()


def sentence(n):
    w = [rnd.choice(WORDS) for _ in range(n)]
    return " ".join(w).capitalize() + "."


def para():
    return " ".join(sentence(rnd.randint(8, 18)) for _ in range(rnd.randint(2, 4)))


def jmap(*calls):
    body = {"using": ["urn:ietf:params:jmap:core", "urn:ietf:params:jmap:mail"], "methodCalls": list(calls)}
    req = urllib.request.Request(BASE + "/jmap/", data=json.dumps(body).encode(), method="POST",
                                 headers={"Authorization": AUTH, "Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=60) as r:
        return json.load(r)["methodResponses"]


session = json.load(urllib.request.urlopen(urllib.request.Request(BASE + "/jmap/session", headers={"Authorization": AUTH})))
ACCOUNT = session["primaryAccounts"]["urn:ietf:params:jmap:mail"]
UPLOAD = session["uploadUrl"].replace("{accountId}", ACCOUNT)
INBOX = next(m["id"] for m in jmap(["Mailbox/get", {"accountId": ACCOUNT}, "m"])[0][1]["list"] if m.get("role") == "inbox")
NOW = time.time()
PNG = base64.b64decode("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")
PDF = b"%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj 2 0 obj<</Type/Pages/Kids[]/Count 0>>endobj\ntrailer<</Root 1 0 R>>\n%%EOF\n"


def message(when, sender, subject, text, html=None, reply_to=None, attach=None):
    m = EmailMessage()
    m["From"] = email.utils.formataddr(sender)
    m["To"] = USER
    m["Subject"] = subject
    m["Date"] = email.utils.formatdate(when)
    m["Message-ID"] = email.utils.make_msgid(domain="bench.example")
    if reply_to:
        m["In-Reply-To"] = reply_to[-1]
        m["References"] = " ".join(reply_to)
    m.set_content(text)
    if html:
        m.add_alternative(html, subtype="html")
    if attach:
        name, data, typ = attach
        maintype, subtype = typ.split("/")
        m.add_attachment(data, maintype=maintype, subtype=subtype, filename=name)
    return m


def newsletter(name):
    rows = "".join(f'<tr><td style="padding:12px;border-bottom:1px solid #eee"><h3 style="margin:0;color:#0b57d0">{sentence(5)}</h3>'
                   f'<p style="margin:6px 0 0;color:#333">{para()}</p></td></tr>' for _ in range(4))
    return (f'<html><body style="margin:0;background:#f4f4f4"><table width="600" align="center" cellpadding="0" cellspacing="0" '
            f'style="background:#fff;font-family:Arial"><tr><td style="background:#123;color:#fff;padding:20px;font-size:22px">{name}</td></tr>'
            f'{rows}<tr><td style="padding:12px;font-size:12px;color:#888">You get this because you signed up. '
            f'<a href="https://example.org/unsubscribe">Unsubscribe</a></td></tr></table></body></html>')


def build():
    out = []
    while len(out) < COUNT:
        when = NOW - rnd.uniform(0, 60 * 86400)
        kind = rnd.random()
        if kind < 0.5:
            # A conversation, oldest first, a few hours apart.
            sender = rnd.choice(PEOPLE)
            topic = rnd.choice(TOPICS)
            refs = []
            for i in range(rnd.randint(2, 5)):
                m = message(when + i * 3 * 3600, sender, ("Re: " if i else "") + topic, para() + "\n\n" + sender[0].split()[0], reply_to=refs or None)
                refs = refs + [m["Message-ID"]]
                out.append((when + i * 3 * 3600, m))
        elif kind < 0.75:
            name, addr = rnd.choice(LISTS)
            m = message(when, (name, addr), f"{name}: {sentence(4)[:-1]}", para(), html=newsletter(name))
            m["List-Unsubscribe"] = "<https://example.org/unsubscribe>"
            out.append((when, m))
        else:
            sender = rnd.choice(PEOPLE)
            attach = None
            if rnd.random() < 0.4:
                attach = rnd.choice([("report.pdf", PDF, "application/pdf"), ("chart.png", PNG, "image/png")])
            out.append((when, message(when, sender, rnd.choice(TOPICS), para() + "\n\nBest regards,\n" + sender[0], attach=attach)))
    out = out[:COUNT]
    out.append((NOW - 60, message(NOW - 60, ("Sky Travel", "bookings@skytravel.example"), "Your booking LOS-LHR is confirmed",
                                  "Flight SW 412 departs Lagos at 23:15 on 14 December.\n\n" + para())))
    out.append((NOW - 5 * 86400, message(NOW - 5 * 86400, PEOPLE[6], "Report cards for Year 4",
                                         "Tobi did very well this term. " + para() + "\n\nGrace")))
    return out


def upload(raw):
    req = urllib.request.Request(UPLOAD, data=raw, method="POST", headers={"Authorization": AUTH, "Content-Type": "message/rfc822"})
    with urllib.request.urlopen(req, timeout=60) as r:
        return json.load(r)["blobId"]


done = 0
batch = {}
mail = build()
for i, (when, m) in enumerate(mail):
    kw = {} if rnd.random() < 0.25 else {"$seen": True}
    batch[f"m{i}"] = {"blobId": upload(m.as_bytes()), "mailboxIds": {INBOX: True}, "keywords": kw,
                      "receivedAt": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(when))}
    if len(batch) == 50:
        r = jmap(["Email/import", {"accountId": ACCOUNT, "emails": batch}, "i"])[0][1]
        done += len(r.get("created") or {})
        batch = {}
if batch:
    r = jmap(["Email/import", {"accountId": ACCOUNT, "emails": batch}, "i"])[0][1]
    done += len(r.get("created") or {})
print(f"imported {done} of {len(mail)} messages into {USER}'s Inbox")
if done < len(mail):
    sys.exit(1)
