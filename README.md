# Hearth

Hearth is a self-hosted suite for a family, a team or a school: files
with desktop and phone sync, mail, calendars, contacts, tasks, notes,
chat and calls, office documents, PDF tools, passwords, photos, team
sites and an assistant, in one web app on your own server. It is written
in Go, with a TypeScript web app and Rust engines.

Self-hosters: full documentation at https://docs.hearthsuite.cloud

![The mail screen: folders, the conversation list and an open message](docs/manual/images/mail-inbox.png)

## Features

- Files: folders, versions, trash, tags, sharing with people, groups and
  links, external storage, quotas and end-to-end encrypted folders.
- Sync: Hearth's own sync engine for the desktop and phone apps, and
  WebDAV, CalDAV and CardDAV for other apps.
- Mail: Hearth Mail and any IMAP, JMAP, Gmail or Microsoft mailbox side
  by side, with search by meaning, scheduled sending, snooze and rules.
- Calendar, contacts and tasks, with date polls and appointments people
  book themselves: a phone call, a visit, or a meeting in Talk,
  BigBlueButton, Google Meet, Zoom, Teams, Webex or Jitsi Meet.
- Interview days: a timetable, a link for each person, and calls that
  follow on by themselves.
- Notes: notebooks and diaries with tables, checklists, ink and
  drawings, co-edited live, imported from OneNote and Markdown.
- Talk: encrypted or standard chats, threads, voice messages, calls
  with screen sharing, breakout rooms, a whiteboard and meetings.
- Office: Word, Excel and PowerPoint files edited together in the
  browser.
- PDF: read, annotate, edit text in place, fill and make forms, sign,
  and request signatures from others.
- Reader, Spaces, Tables, Forms, Deck, References, Passwords and Photos.
- Copilot: an assistant that reads your files, mail and notes when you
  ask, searches the web, and makes documents, charts and presentations.
- Administration: invitations, groups, passkeys, two-factor, OpenID
  Connect, SAML and Kerberos, security policies, retention and legal
  holds, an audit log and backups with restic.
- Native apps for iPhone, iPad and Android (hearth-native). Android:
  [Hearth Suite](https://play.google.com/store/apps/details?id=com.maintainer.hearth)
  and [Hearth Talk](https://play.google.com/store/apps/details?id=com.maintainer.hearth.talk)
  on Google Play.

## Install

Hearth runs on one Linux server with Docker Compose (2 cores, 6 GB of
memory, a domain name). In short:

```sh
mkdir -p /srv/hearth && cd /srv/hearth
# copy docker-compose.yml and .env from the quick start, set the passwords
docker compose up -d
docker compose exec -T hearth /hearth user create --username admin --admin < admin-password.txt
```

Then put a reverse proxy with HTTPS in front of port 8080. The
[quick start](docs/manual/admin/quick-start.md) has every step, and
[Installing and updating](docs/manual/admin/install.md) the details.

## Documentation

The documentation is at https://docs.hearthsuite.cloud, in three manuals:

- [User manual](https://docs.hearthsuite.cloud/user/index.html): using
  Hearth (also in Hearth under Help; source in docs/manual/user)
- [Administration manual](https://docs.hearthsuite.cloud/admin/index.html):
  installing and running it, with the configuration reference (also
  under Help for admins; source in docs/manual/admin)
- [Technical reference](https://docs.hearthsuite.cloud/reference/index.html):
  the architecture, building from source, the tests, adding a module,
  the HTTP API and its operations, WebDAV, CalDAV and CardDAV, the sync
  API, the Talk formats and the sign-up hooks (source in
  docs/manual/reference and in docs/)

- Building from source and the tests:
  [building](docs/manual/reference/building.md) and
  [testing](docs/manual/reference/testing.md)
- Interfaces for other programs: the
  [HTTP API](https://docs.hearthsuite.cloud/reference/http-api.html),
  [WebDAV, CalDAV and CardDAV](https://docs.hearthsuite.cloud/reference/dav.html),
  the [sync API](https://docs.hearthsuite.cloud/reference/sync-api.html)
  and the [Talk formats](https://docs.hearthsuite.cloud/reference/talk-format.html)

The working notes stay in the main repository and are not in the copy on
GitHub: AGENTS.md (the working rules), docs/features.md (how each part
works), docs/development.md, docs/operations.md (running the live server),
and the roadmap, decisions, progress and plans in docs/.

## Contributing

People add apps to Hearth by writing them into it and proposing them on
GitHub. [CONTRIBUTING.md](CONTRIBUTING.md) says what fits and how it
goes, and [Your first app](docs/manual/reference/first-app.md) builds a
small one step by step.

## Licence

GNU Affero General Public License, version 3 or later (LICENSE). Run a
changed copy as a service and the people using it are entitled to its
source. The parts that keep their own licences (onenote/ MPL-2.0, the PDF
engine MIT OR Apache-2.0, test files, fonts, citation styles and models
from other projects) and the credits are in NOTICE.
