# Hearth

A self-hosted cloud for files, calendar, contacts, mail, documents, PDFs and
signing, with an assistant that works across all of it. Written in Go, web
first.

Hearth is the working name; it can change.

Its aim is a suite in the way Microsoft 365 is:

- Files as OneDrive and SharePoint (team spaces, wikis)
- Mail as Outlook (Tidings and Hearth Mail)
- Chat and calls as Teams (Matrix and LiveKit)
- Calendar, contacts and tasks
- Office through Hearth Office (a fork of Euro-Office)
- An assistant across all of it

There is one sign-in, one search and one notification stream. Each part
still runs on its own and speaks open standards.

Status: phases 0 (foundations), 1 (files), 2 (calendar, contacts,
tasks), 3 (mail), 4 (Spaces), 4a (file encryption), 5 (the Copilot) and 6
(PDF, signing, readers) are built and run at cloud.example, with
Office, Notes and Markdown files from phase 7, Passwords and Deck from
phase 8 and the first step of Photos (phase 8b); see the [roadmap](docs/roadmap.md).

Mail, with an invitation answered into Hearth Calendar:

![The mail screen: folders, the conversation list and an invitation card with Accept, Maybe and Decline](docs/screenshots/mail.png)

| Home | Files | Calendar | Mail on a phone |
| --- | --- | --- | --- |
| ![Home, Files first: Upload, recent files with who did what, the agenda, tasks and storage](docs/screenshots/dashboard.png) | ![The file list](docs/screenshots/files.png) | ![The calendar week](docs/screenshots/calendar.png) | ![The inbox at phone width](docs/screenshots/mail-phone.png) |

Every app has one frame: a quiet header with the launcher, search and the
account, a navigation on the left, the content, a sidebar for details
([design](docs/design.md)). It follows Microsoft's Fluent 2 design
system: its colours, type, spacing, corners, shadows and motion as tokens,
light, dark and high contrast ([design system](docs/design-system.md);
admins see every component under Administration, Design system). Admins
theme it with their organisation's colour, from which the accents are
made, and the desktop and phone sync apps take the same colours.

How it fits together ([architecture](docs/architecture.md)):

<img src="docs/figures/architecture.svg" alt="Browsers and the apps reach Caddy, which passes them to one Go program, hearth, and to Hearth Office and Vaultwarden. Hearth keeps data in Postgres and Valkey and files on disk, and uses ClamAV, its own Qdrant, LiteLLM and people's mail servers" width="400">

## What works now

- Accounts with a username or email and a password (argon2id).
- Two-factor sign-in: an authenticator app (TOTP), passkeys, backup codes.
- A new email address becomes the account's only with the code mailed to
  it; the old address is told. Guests keep the address they were invited
  with.
- Passkey sign-in without a password.
- App passwords, one per device, each revocable. Each is made for one
  purpose: Files and DAV (files, the sync apps, calendars and contacts)
  or Mail (a mail program, with the calendars and contacts of the same
  phone account, and never files). Mail is offered to people with a
  Hearth Mail mailbox, once the mail server's channel is set up.
- Set up Android (Settings, App passwords): the email address, Hearth
  Mail's server and a new Mail app password, each with a copy button, to
  type into an Android phone's own Exchange setup in the Gmail app. The
  password is shown once and is revoked like any other. Offered where a
  Mail app password is, and only when Hearth knows Hearth Mail's address
  (MAIL_PROVISION_URL).
- Sessions: a list of signed-in browsers and phone apps, sign out one or
  all others.
- Sign-in and push notifications for the phone app (see The phone app).
- Password confirmation before security changes and admin actions.
- Wrong passwords and codes held back with growing waits, never a
  permanent lockout: for a password two wrong tries free, then 1
  minute, then 5 minutes, then that method closed for a day; codes one
  free, then 1 minute, then a day. Each account and each
  kind of secret has its own count, so does each network, and the
  answer is the same whether the account exists or not.
- Known devices: a browser or phone that signed in before keeps its own,
  more lenient count, so a stranger's guesses never lock the owner out
  of their usual device.
- Wrong app passwords are counted per app password: a forgotten device
  with an old one holds back only itself, and the right one always
  signs in. Admins can clear a person's sign-in waits.
- Sign-in through the organisation's own identity provider (OpenID
  Connect: Zitadel, Keycloak, Microsoft Entra, Google Workspace, Okta;
  Hearth is a client only, never a provider), set up in Administration,
  Sign-in: the issuer, the client, the claims for username, address,
  name and groups, accounts made at the first sign-in or for invited
  people only, and groups from the provider's claim kept in step at
  every sign-in. Microsoft Entra ID has a preset (the tenant, its claims
  and app roles, its own verified-address claims, front-channel logout;
  docs/plans/organisations.md, section 6). A "Sign in with ..." button on the sign-in page; a
  policy can make it the only way in for everyone or chosen groups
  (Hearth's admins keep their own sign-in). An existing account is
  linked by the provider's verified address once its owner gives its
  password. Access ends when the provider disables or deletes someone
  (Hearth asks it every ten minutes, which needs the offline_access
  scope); back-channel logout and signing out at the provider too are
  supported; the provider's own two-factor can count. PKCE, state and
  nonce on every round trip; the phone app signs in through the
  system's browser sheet.
- Sign-in through a SAML 2.0 identity provider instead (AD FS, Microsoft
  Entra ID, Okta, Keycloak, Shibboleth; Hearth is a service provider
  only): the provider's metadata by address or pasted, attributes for
  username, address, name and groups, Hearth's own metadata to copy,
  signed assertions required, encrypted assertions read (or required),
  sign-ins started at Hearth or (if allowed) at the provider, and single
  logout both ways. The same account rules as OpenID Connect.
- Kerberos sign-in: browsers on computers joined to Active Directory,
  FreeIPA or an MIT realm sign in without a password (HTTP Negotiate,
  checked with the realm's keytab; mutual authentication). Administration,
  Sign-in: the realm, the service principal, the keytab (stored sealed;
  its keys listed), a principal matched to the account linked to it (by
  an admin, by the person in Settings, or made by Kerberos) or to the
  whole address at the realm's mail domain, accounts made at the first sign-in when
  creating accounts is open, a button on the sign-in page or a try as it
  opens. A ticket counts as the password (the account's second step
  still applies) unless the admins count it as both factors. Off by
  default ([admin manual](docs/manual/admin/signin.md#signing-in-with-kerberos)).
- Planned, not built: sign-in through a provider interface, and magic
  links and new-device mail on Hearth's own sign-in
  ([the plan](docs/identity.md)). LDAP is not supported.
- Help in the account menu: the user guide and, for admins, the
  administration guide (docs/manual), with search across the pages a
  person may read; each page loads when opened, nothing on the first
  page.
- The sign-in page asks for the username or email first, with the passkey
  and the organisation's button on the same page, then for the password.
  Guests have their own Guest sign in page.
- Sign-in with a code mailed to the account's address in place of the
  password (Get a code); an authenticator app or a passkey is still asked
  after it. Admins can switch it off for members (default on).
- Forgot password: a link mailed to the account's address works once,
  for 30 minutes, sets a new password, signs every other browser out and
  signs in. The page answers the same for every name.
- Creating an account from the sign-in page, when the admins allow it
  (Administration, Sign-in: Off by default, Open, or Needs approval, for
  any address or only the domains named): name, username, email and
  password, then a link mailed to the address; with Needs approval the
  admins are notified and approve or decline in Administration, Users.
- Admin: create, disable, enable and delete users (deleting removes their
  files, versions, previews, trash, shares and sessions too), reset
  passwords and two-factor, make admins, groups, the audit log.
- Admin: add people by email alone, one or many addresses at once: each
  gets an account at once and a mailed link to set their password (7
  days; Forgot password mails another later). Mail a link sends one to
  an existing account.
- Invitations: an admin, or a group's admin for their own groups, invites
  a person by address; the mailed link works once, for 1 to 30 days, and
  the person chooses their own username and password and arrives signed
  in. Open invitations can be sent again (a new link) or revoked. Nothing
  is mailed to placeholder addresses or to addresses that have an account.
- Security policies for organisations, off until an admin sets one, for
  everyone or per group (Administration, Security): two-factor required,
  with a grace period of sign-ins and days, after which sign-in stops at a
  setup step until an authenticator app, a passkey or (if allowed) emailed
  codes are set up; recovery is an admin's two-factor reset. Sign out
  after N minutes unused (with a warning a minute before, across tabs) and
  a longest session in hours, and sign-in through the organisation's
  provider only. End-to-end encrypted folders by default, or required,
  for the folders people make at the top of their files (a plain one is
  refused through the web, WebDAV and the sync apps); never encryption
  at rest forced on everyone. A sharing policy: public links on or off
  (links made before stop working while the policy does not allow them),
  a password and an end within N days for every link, sharing with other
  servers and with guests on or off. Watermarks: PDFs and pictures shown,
  previewed or downloaded through the covered people's public links carry
  the link and the time, and those the covered people open view only
  (shared with them, a space they only read) carry their name, address
  and the time, drawn by the PDF and picture engines, in zips too; Office
  documents opened view only then open in secure view with the same
  mark. End-to-end files are never marked (the server cannot read them),
  and WebDAV and the sync apps get the stored bytes. An audit of reads (who opened or
  downloaded which file, message, contact or event), off by default and
  on for everyone or a group, beside the audit log in Administration,
  Audit log; both export as CSV or JSON Lines (also `hearth audit
  export`), and entries are kept for a number of days or always. The
  audit log is tamper-evident: each entry is chained to the one before
  by a SHA-256 hash, each day's head is anchored (logged, and copied
  into the backup's keys repository), Verify in Administration, Audit
  log checks the whole chain, and the export carries every entry's
  hashes, which `hearth audit verify --file` checks on their own.
  Retention: deleted files and old versions kept at least N days for
  everyone or a group, and in a space's library for its retention days;
  a legal hold on chosen people (Administration, Legal holds) keeps their
  trash, every version, their account, their mail (nothing destroyed
  through Hearth, and their Hearth Mail mailbox held on the mail server
  too) and their Talk messages (no deletions) until it is released, and
  a hold on a space keeps its libraries' trash and versions and the
  space itself. An AI policy: the Copilot off, only some of the
  admins' models, web search off, and the areas it may reach (mail,
  files, calendar, notes). A model provider that sees health data needs
  its own agreement (a BAA under HIPAA, a data processing agreement under
  GDPR): point LiteLLM at a provider that signs one, or at a model on your
  own hardware. Remote wipe of a lost device: an admin (Administration,
  Users) or the person (Settings, Sessions) ends every session, sync
  device and app password, and the apps delete Hearth's data when they
  next connect. SCIM 2.0 provisioning (Administration, Sign-in): the
  organisation's directory (Entra, Okta, ...) makes, changes, switches
  off and removes accounts and groups with its own token. A "Regulated
  preset" button fills everyone's policy with the strict values at once
  (two-factor, short sessions, end-to-end folders by default, links with
  passwords and ends, no guests or other servers, reads audited and kept
  six years, no web search) and says what it set; each stays editable. The phone app is not signed out by these:
  it locks instead. App passwords and sync devices keep working. Hearth
  provides the controls; no software is HIPAA certified
  ([the plan](docs/plans/organisations.md), section 4).
- A weekly summary mail for admins: what needs their attention, then the
  week's figures (see Weekly summary for admins).
- Passwords: a Bitwarden-compatible password manager, encrypted in the
  browser, shared through organisations, the same vaults in Bitwarden's
  own apps (see Passwords).
- Teams that people make and run themselves; guest accounts that see only
  the teams they are let into.
- Notifications under the bell, delivered live to every open tab and to
  the phone apps. One read, dismissed or cleared anywhere (a tab, a
  phone) is told to the person's other tabs and apps over the event
  stream (`notifications`), so every bell and its count follow at once,
  and to their phones by a silent push with the unread count left, on
  which the apps also take off the lock screen what it still shows of
  those notifications. `DELETE /api/v1/notifications?through=<id>`
  clears all up to the newest one the asker had listed.
- Notifications in the browser, by Web Push: the bell's notifications
  (shares, calendar reminders, signing, Talk's thread replies and the
  rest), new mail, Talk's messages and Talk's calls reach a browser that turned them on
  (Settings, Profile, or Mail's own switch and bar), even with no Hearth
  tab open. Hearth's service worker shows them as the browser's own timed
  notification, kept in the system's notification centre after, and a press
  opens the place in an open Hearth tab or a new one. Nothing shows twice:
  with a Hearth tab in front, the bell, the ringing call, the chat or the
  mailbox on screen shows the news instead, and a notification read or dismissed
  elsewhere leaves the notification centre. A call answered elsewhere
  stops ringing; one nobody answered becomes a missed call. A chat's new
  messages are one notification per chat, brought up to date ("3 new
  messages"), naming the chat and who wrote but never the words, and
  none from a chat the person muted. The
  subscription is bound to the browser's sign-in, so signing out stops
  them. `GET /api/v1/push/web/key`, `PUT` and `DELETE /api/v1/push/web`.
- Search across people, teams and settings.
- Light and dark mode, and a layout for phone screens: fields that do not
  zoom the page on iPhone, 44 px touch targets, 16 px side margins,
  dialogs that rise from the bottom as sheets with their buttons in view,
  the notch, the home indicator and the keyboard kept clear, and back
  closing menus and dialogs first.
- Files: one tree per person made of their own files, their spaces'
  libraries, what others share with them and external storage; versions,
  trash (an item restored onto a name that is taken comes back as
  "Notes (restored 2026-11-29 14.05).txt", the minute in UTC), quotas
  (a person's own, else the largest of their groups', else a default for
  everyone; Administration, Users and Groups),
  locks, favourites, tags, comments, recent files, search by name, an
  activity feed, live updates (the open folder catches up after the
  connection drops, a restart or a phone waking), a virus scan on upload
  (see Virus scan);
  Markdown files shown formatted and edited in the browser (see Markdown
  files); plain text files (.txt, .csv, .log, .json, .yaml, .xml, source
  code) shown and edited as text, saved the same way (see Text files);
  pictures and SVG viewed and edited (see Pictures and SVG); web
  pages (.html) shown working in a sandboxed frame (an origin of their
  own, no network), Source a press away. The
  New menu is where things are made: upload files or a folder, a new
  folder, text file (.txt), Markdown file (.md), document, spreadsheet,
  presentation, Typst document or PDF; each is named, then opens, and
  is in the list, brought into view and marked, when it is closed.
- Upload whole folders, picked or dragged onto Files or Home: the
  folders inside are made, empty ones too; the files go up in chunks
  that resume after a dropped connection (10 to 48 MiB, larger on a
  fast line, three at a time per file and four files at once; the
  server writes each chunk into place, so finishing a large upload does
  not copy it again); a folder is one row in the
  uploads panel with its count and bytes, Cancel and Retry; a name
  already there is asked about once (merge, keep both or skip); a folder
  of thousands of files is read as it goes up, so the page stays
  responsive. Folder picking is offered where the browser has it (not on
  iPhones and iPads).
- Drag and drop from the computer, files and folders: onto Files (the
  folder shown, a folder's row, All files in the navigation), anywhere on
  Home (into the upload folder), a space's library, a message being
  written (attached) and a PDF's pages (a PDF inserted after the page it
  is dropped on); an overlay names where the drop goes.
- Upload from a link (Files' New menu and Home's Upload menu): paste an
  address and the server downloads the file into the folder in the
  background, whether or not the page stays open; its progress in the
  dialog (Continue in background, or Stop download after a question) and
  in Files' uploads panel with its speed and time left, and a
  notification when it is done or failed. A dropped or stalled
  connection, or a server error, is tried again and resumed from the
  byte reached when the server allows it; a file over 20 MB on a server
  that takes ranges comes over up to four connections; a deploy or
  restart goes on from the bytes already downloaded. One that takes
  longer than three hours fails with that reason. Only http and https
  addresses on the open internet (never this server's own networks,
  nor IPv6 forms that tunnel back to them, followed through at most five
  redirects, every address pinned as it was judged); the name from the answer or the address, its
  content checked against its extension; at most 5 GB (Administration,
  Uploads from links) and the folder's free space; three at a time per
  person and four at once across the server (more wait, shown as Waiting); scanned and indexed as any upload, and in the audit log.
- Selecting in every list (Files, its trash and other views, the
  pickers, the Timeline view, Mail, Notes' pages, Spaces' libraries and lists,
  References), as in
  Google Drive and OneDrive: no boxes until you hover a row; click the
  box or the icon, Ctrl or Cmd-click, Shift-click for a range, Ctrl or
  Cmd+A for all, Escape to clear; the arrows, Space and Enter on the
  keyboard. On a phone, press and hold a row, then tap to add more; the
  actions, the count, Select all and Done sit in a bar at the foot, and
  Back leaves selection. Every list's menu has Select too.
- Archives (see Archives): Compress files and folders into a zip, with a
  password (AES-256) if wanted; Extract a zip, tar, tar.gz, tar.bz2,
  tar.xz or RAR here or into a folder of its name; look inside one in
  its details (Contents) and extract only the items chosen. Selected
  items download together as one zip, streamed.
- Rename many at once: select several files or folders, then Rename;
  a pattern with {name} and a number {n} (its start and digits), or
  find and replace in the names; extensions kept; every new name shown
  first, and nothing renamed while one would clash.
- Encryption per folder or account: at rest with server-held keys, or end
  to end, encrypted and decrypted in the browser (see Encryption).
- Spaces' libraries in Files for everyone in the space, viewers too (read
  only), listed under Spaces; a quota per library (Administration,
  Spaces). Admins' team folders became spaces: same files, same storage.
- External storage as folders: S3, SMB, SFTP, FTP, WebDAV, another
  Hearth or compatible server, server folders, Google Drive, OneDrive, Dropbox;
  mounted by admins for everyone or by people for themselves.
- Primary storage on local disk or any S3.
- Backups of the whole server (Administration, Backups): encrypted and
  deduplicated with restic, to a folder, S3 (MinIO), Backblaze B2,
  Scaleway or SFTP; nightly, kept by days, weeks, months and years;
  tested every week by a real restore into a throwaway copy; restored
  whole, for one person or for one folder (see Backups). A failed backup
  or restore test is emailed to the admins. A restored copy beside the
  running server starts with MAIL_PROVISION_URL or its token unset, or
  with both mailbox switches off.
- Personal backups (Settings, Backups): each person copies all their
  files, or folders they choose, to their own S3, WebDAV, Hearth or
  compatible server, SFTP, Google Drive or OneDrive, as plain files or encrypted to their
  own age key.
- Scheduled jobs that run at their time to the second, once across
  instances, with retries; visible in Admin.
- Sharing with people, groups, teams and guests in roles: Can view or
  Can edit, and whether they may share on (never more than one has).
  Each file's Sharing section lists everyone who reaches it and why:
  the owner, its own shares, the shares of folders above it, a team
  folder's teams.
- Sharing with someone outside by their address: they become a guest,
  get a mail saying what was shared, and sign in with a code mailed to
  that address, never a password. A guest sees only what is shared with
  them, and is switched off after 180 days without signing in. A link
  can still be sent by mail on its own.
- Shared, in three tabs: what others share with you, what you share
  with people, and your links, each with Remove. Something new shared
  with you is in your files at once, where it syncs;
  in Settings, Files you can have each one wait under Shared until you
  add it instead. It never hides something of your own with the same
  name: it arrives as "Team (2)", and the same holds for a space's
  library and an external storage. One that waits already opens from
  Shared, and search, the Copilot, Recent and References find it,
  marked "Shared with you", as Google Drive does. Lists mark shared
  items with a people mark, and a globe for those anyone with a link
  can open.
- Public links: a password, an expiry date, a download limit, hidden
  downloads, a label and a note; upload-only drop folders (uploads go up
  as signed-in ones do: in chunks, several files at once); links sent by
  mail.
- Saved downloads and ranged requests (a resumed download, a player
  seeking) are sent with `Cache-Control: no-transform`, so a proxy that
  compresses (Caddy's `encode`) leaves them alone: the browser shows the
  size and the time left, and a download can resume.
- A details pane for every file and folder: the preview and facts, then
  Sharing, Chat (the file's own conversation in Talk), Activity, Versions (compare a version with the current one:
  the changed lines of a text file, a redline of a document or
  presentation, the changed cells of a spreadsheet, a PDF's pages side by
  side; restore; name a version to
  keep it), Comments (Office documents use the editor's own comments and
  chat instead of Comments and Chat), Tags and the
  sections other apps add, each opening in place. An internal link
  (/files/id/<id>) shows a file in its folder for anyone who can reach
  it (their files, a space's library, a share): scrolled to, selected and
  marked, its details beside it on a computer. The address it lands on
  (/files/all/<folder>?select=<id>) can be copied and shared.
- Sharing with people on other servers (Hearth or compatible) through Open
  Cloud Mesh, both ways: shares from elsewhere appear as folders once
  accepted.
- Metrics for Prometheus, JSON logs (one line per request and per job, no
  personal content), error reports to GlitchTip (README, "Logging and metrics").
- Versioned PHP password_hash hashes are read as they are, for importing
  accounts from other servers.
- WebDAV, and the endpoints the desktop and phone sync apps call
  (status, capabilities, login flow v2, chunked upload).
- Contacts: address books with groups, photos, birthdays, addresses and
  notes; search by name, email or phone; vCard import (2.1, 3.0, 4.0) and
  export; finding and merging duplicates; sharing address books.
- Tasks: an Inbox for every account (or another default list of your
  choice), lists with sections, subtasks, due dates and times, priorities
  1 to 4, repeating tasks, reminders, labels and notes; Today (with what
  is overdue), Upcoming by day, Important and All views; sharing lists.
  Quick add reads a line as it is typed: "Call the bank tomorrow 9am
  #Errands /Phone @money p1" or "Water the plants every day", with the
  words it understood marked.
- A launcher behind the header's nine dots, or Ctrl+K: find an app or a
  file by typing, the apps opened last, the apps as tiles and recent
  files with the folder each is in. New things are made in Files' New menu. Each person can reorder and
  hide apps. People cards (photo, name, ways to reach someone) wherever a
  person appears.
- Calendar: day, week, month and agenda views; repeating events with
  changes to one occurrence or the following ones; time zones; reminders;
  attendees with their busy times and suggested free times; invitations
  answered; drag to move and resize; calendars shared with people, groups
  and teams, published, subscribed to by web address, imported and
  exported as .ics; Talk meetings in events. See "Calendar" below.
- Appointments: booking pages people book without an account, and date
  polls where people say which times suit them. See "Appointments" below.
- Mail: several mailboxes on any server (JMAP, or IMAP and SMTP such as
  Gmail and Outlook), each with its own sign-in; combined folders; new
  mail live and as notifications; invitations into Hearth Calendar;
  attachments from and into Files; snooze, send later and reminders to the
  second; rules, out of office and blocked senders; search by words and by
  meaning. See "Mail" below.
- Dictate, voice typing: a microphone in mail compose, comments, Notes
  pages, and task and event descriptions. See "Dictate" below.
- Spaces, as SharePoint: a space with every team, communication spaces and
  hubs, pages built from blocks with drafts, versions and approval, news,
  a wiki, publishing to the web,
  document libraries and lists with columns, views and permissions,
  approvals. See "Spaces" below.
- Tables, as Microsoft Lists and Airtable: tables of one's own or shared,
  a grid that types like a spreadsheet, views with filters, sorts,
  grouping and a summary row, choices in colours; a space's lists are
  tables too. See "Tables" below.
- Forms, as Google Forms and Microsoft Forms: questions of fifteen kinds
  in sections (ranking among them, and Other on choice questions), rules
  that show a question or section only for some answers, required
  answers, lengths, ranges and patterns, file uploads into the owner's
  Files, quizzes with scores, a header picture and a QR code; answered
  through a link by anyone, by people signed in, or by people chosen, or
  inside a space's page, with dates, a most answers, one answer each and
  changing one's answer; each answer a row of a table, summed up with
  charts and told to the owner; answers imported from a file; an answer
  keeps who gave it by name after their account is deleted. See "Forms"
  below.
- Office: Word, Excel, PowerPoint and OpenDocument files open in the
  browser, full screen inside Hearth, with co-editing, a version kept on
  every save, shares and public links honoured, and new documents,
  spreadsheets and presentations from Files' New menu. The engine
  is Hearth Office. See "Office" below.
- Reader: EPUB books and PDFs in a reading view with progress kept per
  person, highlights and notes, a Library of what one is reading, and read
  aloud. See "Reader" below.
- PDF: a workspace to view, comment, fill in, edit, reorder, merge, split,
  compress, redact, recognise text, convert and compare PDFs. See "PDF"
  below.
- Signing: your own signatures, certificate signatures with timestamps
  and long-term validation, signing requests to others with identity
  checks, an audit trail and a signing certificate, and verifying signed
  files. See "Signing" below.
- Deck: boards of cards in stacks, with labels, assignees, due dates,
  checklists, attachments, comments and sharing. See "Deck" below.
- Files' Timeline view: the pictures and videos of a folder (or of all of
  Files) by the date taken, with a viewer, video playback and editing.
  See "Timeline" below.
- Immich: connect your own Immich to pick its photos in Talk, Mail, Notes
  and Spaces, and send pictures from Files to it. See "Immich" below.
- A change feed of every file change per storage, for Hearth's own sync
  engine ([the plan](docs/sync.md), [the protocol](docs/sync-api.md)). The
  engine and its HTTP API are not built yet; until then the desktop and
  phone sync apps sync over WebDAV.
- The Copilot: an assistant beside every app and on a screen of its own,
  answering from your files, mail, calendar, contacts, tasks and spaces
  with links to its sources, and drafting mail, events, tasks and files
  once you confirm. See "Copilot" below.
- Notes, as OneNote: notebooks, sections and pages with typed text,
  pictures and files, stylus ink and Excalidraw sketches; pages filed in
  several sections, links between pages with backlinks; live co-editing;
  a web clipper; imports from Joplin, Evernote, OneNote and Markdown
  notes. Every page is a Markdown file in Files. See "Notes" below.

## Spaces

A space is a place that belongs to an audience: a team (every team has
one, made with it), groups, named people, or everyone. Its files, pages,
tables and forms are inside, and its member list says who is in. Spaces
live at /spaces/<address>; the launcher lists Spaces for people in one.
How it is built: [docs/spaces.md](docs/spaces.md).

- Sections: Files (its libraries), Pages, Tables, Forms and Members, each
  shown when it holds something, and to managers always; a team's space
  links its team. Without a home page, the front page lists what is
  inside.
- Members: who is in and their role (Can view, Can edit, Can manage), for
  everyone in the space; managers change it with Manage access.
- Members may share: a space's switch letting people who can edit share
  its files too (managers always may).
- The wiki: a tree in your own order (drag, or
  Move), an emoji per page, templates, [[links]] with Linked from, a
  trash kept for 30 days, and PDF or Markdown downloads with subpages.
- Ready spaces: Club, Family, Project or Class make a space with its
  lists, wiki pages and a home page of what is new, coming up and to do;
  a team's space links the team's chat.
- Publish to the web: a whole space, its wiki or a page with its
  subpages as a read-only public link, with an optional password and
  end date, taken down at any time. A published space looks like the
  space itself: the same side menu (Home, Files, Pages, News, Wiki,
  Tables), header, search and pages, with only what the link includes,
  on computers and phones, light and dark. An organisation policy can
  turn publishing off.
- In Files: Spaces lists the libraries of every space one is in, viewers
  too (read only); each opens as a folder at the top of one's files and
  syncs. A library under content approval shows there to its editors
  only. A file's Sharing section lists who reaches it through the space.
- Comments under pages, news posts and wiki pages: replies, @mentions
  (told under the bell, on phones and by mail unless switched off),
  reactions, editing and deleting one's own, live as others write; a
  count on news cards. Per space: everyone who can view, members, or off.
  Never on published web pages.
- Comment moderation, off until an admin turns it on (a space may turn
  it on or off for itself): a LiteLLM model scores each comment for
  abuse, spam, sexual content, violence and self-harm; per category, a
  score under "allow" posts, one up to "block" is held for the space's
  managers to approve or reject (in Approvals; admins see every one),
  and one at "block" or over is refused with a short reason. Reviews are
  in the audit log.
- Administration, Spaces: every space with its managers, its libraries'
  size and quota; add a manager, delete a space that is no team's;
  comment moderation and the comments held for review.

- Select files in a library or items in a list to delete them together.
- Team spaces (one per team: its owners and admins have full control, its
  members edit) and communication spaces (an intranet or a department;
  readable by everyone or by chosen people, groups and teams). Any space
  can become a hub; spaces that join it show its links and its news rolls
  up theirs.
- Pages built from blocks: text (Markdown), pictures from the space's
  libraries, quick links, embeds from allowed hosts, a library, a list,
  news, people and the next events of a calendar. Saving keeps a draft
  version that only editors see; publishing makes the version readers see.
  Every version can be opened and restored. A space can ask for an owner's
  approval before pages and news are published.
- News posts, on the space, its hub and the Spaces home.
- Wiki pages: a tree, Markdown, `[[Title]]` links and backlinks.
- Document libraries, on the same storage as Files (versions, trash,
  previews, sharing and the virus scan included): columns of every kind
  kept with each file, views with filters, sorting and grouping, check-out
  and check-in, content approval (readers see the last approved version),
  retention and holds. Everyone in the space sees its libraries in Files,
  so the desktop and phone sync apps sync them; check-out and holds apply there too.
- Lists: tables of the space (see "Tables"), drawn in the space with the
  Tables grid: text, notes, numbers, currency, yes/no, dates, choices,
  people, lookups, links, email, phone, ratings and calculated columns;
  views; forms that anyone who reads the space may fill in, with each
  person seeing only their own answers if the list says so; versions of
  every item; content approval.
- Permissions: the roles Can view, Can edit and Can manage for people,
  groups, teams, a team's owners or everyone; libraries, lists, pages and single list items
  inherit the space's or have their own.
- Approvals: pages, files and items waiting for approval, and sign-offs
  anyone asks for (any one approver, or all), with reminders at the due
  date. Alerts tell people of changes to a list or library at once or
  once a day.
- Search within a space, over pages, items and file names.

## Tables

Tables are a person's own, shared with people, groups, teams or everyone
(Can view, Can edit, Can manage), or a space's lists. Members have the app;
a guest has it once a table is shared with them. How it is built:
internal/tables and [docs/plans/phase-8a.md](docs/plans/phase-8a.md).

- Home lists the tables one reaches, newest change first; New makes one,
  blank or from a template (tasks, issues, contacts, events, links).
- The grid: every row reachable by scrolling, even at 50,000 rows (only
  what is in view is drawn); the header and the first column stay put.
  Click a cell or move with the arrows; type to edit, Enter or Tab to save
  and move on, Escape to leave. Shift with the arrows or the mouse picks a
  block, which copies to and pastes from Excel and Google Sheets (a paste
  past the last row adds rows), clears with Delete and fills down with
  Ctrl+D; Ctrl+Z undoes. Columns are made from the header's "+",
  widened by dragging, moved, hidden and sorted from their menu.
- The sixteen column kinds of Spaces' lists, calculated columns included.
- Views: filters (all or any of them), several sorts, grouping with
  counts, the summary row (filled, sum, average, least, most), shown
  columns and widths. Changes apply at once and are kept with Save view;
  anyone who reads a table may keep views of their own.
- A row's record in the side pane: every column, saved as it changes, and
  its history.
- Live: an open table shows others' changes, and a form's new answers, as
  they come, without a reload; a cell being typed in is left alone until
  it is saved. Two people changing the same row: the second is asked to
  reload instead of overwriting the first.
- Phones: rows as cards, a row's record as a full sheet, New row.
- Rows are selected as in every list, to delete them together.
- Export: what the grid shows (its filters, sort and columns, saved or
  not) as a CSV file or an Excel workbook, from the table's menu. In the
  workbook numbers stay numbers and dates stay dates; times are in the
  reader's own time zone. Large tables stream: the download starts at once.
- Import: a CSV, TSV or Excel (.xlsx) file into a new table (Import on
  Home) or its rows into a table (Import rows in the table's menu). The
  preview shows the first rows with each column's kind guessed from all
  its values (number, currency, yes/no, date, date and time, choice,
  link, email, text); change a column's name or kind, or skip it; into a
  table, columns match by name. The import runs in the background with
  its progress and can be cancelled (nothing it wrote stays). Rows that
  do not fit are left out and listed with why, and can be downloaded as
  a CSV to fix and import again. Separators, Excel's Windows encoding,
  decimal commas, thousands, day- or month-first dates are read as
  written. Up to 200,000 rows and 500 columns.


## Forms

Forms are made by members and answered on the form's own page, signed
in or not. Each form owns a table of its maker's: every question is a
column, every answer a row, so the answers are filtered, sorted and
exported in Tables. How it is built: internal/forms and
[docs/plans/phase-8a.md](docs/plans/phase-8a.md), section 4.

- Home lists one's forms (and those whose tables are shared with one to
  edit), with their state and answers; New makes one.
- Questions: short answer, paragraph, number, email, phone, date, time,
  one choice, several choices, dropdown, linear scale, rating, choice
  grid, ranking and file upload, with help text, required, lengths,
  ranges, how many choices and a pattern with its message. One choice and
  several choices can offer Other, with a line for the person's own
  words, kept in a column of its own. A ranking is put in order with Up
  and Down buttons, or dragged on a computer. Sections are pages of the
  form. A question or section can be shown only when earlier answers say
  so (all or any of several conditions). Changes save by themselves.
- The answers' table starts with Respondent: the name of a signed-in
  person who answered (as it was then; kept after their account is
  deleted), empty for anyone with the link, signed in or not. The owner
  may add columns and rows of their own and edit any value there: the
  summary and a quiz's scores count them, and saving the form leaves
  them alone. Answers keep coming in while the table is edited, its
  columns too.
- Who can answer: anyone with the link (a public link, under the sharing
  policy, with the one per-link limit), people signed in, or people and
  teams chosen; opens and closes at a time, the most answers, one answer
  each and changing one's answer for signed-in people. The address stays
  the same whoever may answer.
- The fill page is the server's own page, phone first and accessible:
  one section at a time, questions asked by the rules as the person
  answers, what is wrong said under the question before sending; it
  works without its script too. Uploads go into the owner's Files, in
  Forms/<the form's name>, at most 50 MB a file.
- Quizzes: an answer key and points per question (one choice, dropdown,
  several choices, short answer, number); each person sees their score
  after sending, after the owner releases the scores, or never, through
  their thank-you page's address only (a stranger's answer still names
  no one). Scores are worked out when shown, so a corrected key scores
  every answer again.
- A header picture, uploaded or chosen from Files, kept in the form's
  folder and shown across the top of the form; a QR code of the form's
  link, made on the server, to download as PNG or SVG.
- Answers: a summary per question with bars, averages, the latest texts,
  Other's words and a ranking's average places; a quiz's scores and each
  question's right answers; the answers' table in Tables; CSV and Excel;
  answers imported from a CSV or Excel file (Tables' import into the
  form's table, each column to a question). The owner is told of each
  answer under the bell, and by email when the form says so.
- A Spaces page can show a form (the Form block) to answer in place; the
  form's own sharing decides who may answer.
- Who may manage a form is who may manage its table (shared from
  Tables); changes to who may answer are in the audit log.

## Mail

Mail stays on the mail servers; Hearth keeps only how to reach each
mailbox.

- Select conversations (as in every list, see What works now) to mark
  them read or unread, star, archive, delete or move to junk together.
- Mailboxes on JMAP servers (Hearth Mail, Stalwart, Fastmail) and on IMAP and
  SMTP servers (Gmail, Outlook, iCloud, Dovecot and others) appear in the
  same screens.
- Each mailbox signs in on its own, with a password, app password or API
  token (a Hearth Mail mailbox with a Hearth app password). Gmail and
  Microsoft accounts can use their own sign-in pages when the server has an
  OAuth client for them. Signing in to Hearth does not open mail by itself.
- Passwords and tokens are sealed with the master key and never reach the
  browser: the web app's requests go through Hearth, which adds the
  sign-in.
- Your own Hearth Mail address is your native mailbox: listed first,
  the sender of new mail by default, removed only by an admin. Gmail,
  Microsoft and any other IMAP or JMAP mailbox are added beside it.
- Several mailboxes for one person: an admin assigns any mailbox of the
  organisation's mail server to a person (Administration, Mailboxes),
  moves it to another person, or leaves it without a Hearth account. No
  password of the mailbox is asked. Every mailbox a person owns is in
  their Mail at once, with its folders, and in their phone profile; they
  can hide one or change the order, not remove it. The password a
  mailbox had on the mail server keeps working for that mailbox alone
  and moves with it. A person's Mail app password opens all their
  mailboxes in any mail program (IMAP, SMTP), or one mailbox when made
  for one (Settings, App passwords). None of it depends on whether the
  mail server takes Hearth app passwords only. Deleting a person locks
  and later deletes the mailboxes they still own, never one moved to
  someone else first.
- Group mailboxes (MAIL_GROUP_MAILBOXES): a mailbox that belongs to a
  group on the mail server is listed in a member's Mail after their own
  mailbox, opened with the member's own sign-in. Nothing is stored for
  it in Hearth and there is no second password. Its folders, counts,
  reading, starring, moving, search inside it, attachments (also from
  and into Files) and new mail as it arrives work as in the person's own
  mailbox. Mail written there leaves from the group's address and names
  the member who sent it in the Sender header; the copy is kept in the
  group's Sent, where the reader shows "Sent by". Read and starred are
  one state for all members. Membership is the mail server's: a member
  added in Administration sees the mailbox at once, a member removed
  loses it at once with a notice, and a change made on the mail server
  itself is followed at the member's next request. All mailboxes,
  search by meaning, the search box in the header, the Copilot, snooze,
  send later and reminders stay on the person's own mail.
- A Hearth Mail mailbox for every new member (Administration,
  Mailboxes): made on Hearth Mail through its management API when an
  invitation is accepted or someone first signs in through the
  organisation's provider, at the address pattern (first.last,
  firstlast, flast, first or the username) on the admin's domain, with
  its quota, and connected as the person's own mailbox with a sign-in
  of Hearth's own. For everyone, or
  for one group's members only. When the account is deleted the mailbox
  is locked and kept for the admin's number of days, then deleted. Needs
  MAIL_PROVISION_URL and its key.
- Bringing in existing members and mailboxes, a switch of its own (off
  until an admin turns it on): the mail server's directory kept in step
  with Hearth's people, every night and after each change. Missing
  mailboxes made; each mailbox's name and quota kept (the settings'
  quota, or a member's own, also one found already set on the mail
  server); mailboxes from before linked to their member by exact address
  (their own mailbox's address first, then their email, never an
  address that is someone else's), with their password left alone and
  each link in the audit log; a mailbox deleted on the mail server made
  again. Only the settings' domain is compared. Accounts that are no
  member's, or that another Hearth marked, are never touched; those
  without a Hearth account are counted in a plain sentence and listed
  with Assign. A mailbox
  found without its person is locked and kept at least seven days. The
  check refuses to act on an incomplete listing or when too many
  mailboxes look gone, and tells the admins. The last check, with what
  it changed, linked and could not do, is on the page, with Check now.
- People's mail passwords kept: when a mailbox from before is linked or
  assigned, the password it already has (as the mail server stores it,
  Argon2id) becomes its owner's Mail app password named Mail, for that
  mailbox only, so the mail programs set up with it keep signing in once
  Hearth checks mail passwords. Revocable
  like any app password. Passwords stored another way are not kept; those
  members are listed on Administration, Mailboxes, with Import now.
- Renaming a member's mailbox from Administration, Mailboxes: offered
  when the person's name changed; the old address stays as an alias, so
  mail to it keeps arriving, and the person's Mail follows.
- Hearth Mail asks Hearth what only Hearth knows, over a private channel
  of its own (never the public address, a shared key on every request):
  whether a sender is in the recipient's contacts or a member, so the
  spam filter leaves their mail in the Inbox; and recipients for phones
  and Outlook (names, words of names and addresses starting with what
  was typed first, members before contacts among them), with the first
  20 members' busy times when asked. Needs INTERNAL_LISTEN and
  MAIL_SERVICE_KEY_FILE (docs/mail-integration.md, section 2).
- Hearth Mail administration in Hearth (Administration, Mailboxes:
  Domains, Mailboxes, Groups, Lists), read and written live through the
  mail server's management API: domains with their DKIM keys, DNS
  publishing and the DNS records they need, switched off and on, added
  and removed; mailboxes with quota and use, aliases (which become From
  addresses in Mail), a new address, new passwords and deletion; group mailboxes and
  their members; mailing lists and their recipients. A Hearth member's
  own mailbox keeps its password and is never deleted there, and its
  domain is never switched off. Automatic DNS publishing is set up
  there too: connect a DNS provider account (Cloudflare and the other
  providers the mail server reaches with one API token) and choose, per
  domain, that account or Manual. The token is sent to the mail server
  once; Hearth does not store it, read it back, log it or audit it.
  Removing a domain with automatic DNS takes the records the mail server
  published for it out of the zone, and only those (the confirmation
  lists them); with Manual every record stays, and the domain's page
  lists the ones the server published as kept by hand. A removal the
  provider refuses is listed with the reason and the records left in
  the zone, to try again or dismiss. The
  mail server's own console opens
  from a button there with the admin's Hearth sign-in and no second one
  ("Hearth Mail's admin console", below).
- Mail limits in one place (Administration, Mailboxes, Limits): recipients
  a mailbox may send to in a day, recipients per message, the largest
  attachment (MB) and messages per SMTP connection, read from and saved
  to Hearth Mail. A value the server does not give shows as unavailable.
  The largest attachment can't be set below MAIL_LINK_THRESHOLD_MB, so
  every file small enough to go attached can be sent.
- A mail policy, for everyone or per group (Administration, Security;
  the strictest wins): organisation mail only, or only mailboxes on
  allowed domains, beside the person's own. The server refuses a mailbox
  it does not allow when it is added and at every use (reading, syncing,
  sending); one added before is switched off with a notice, and nothing
  is deleted on its server.
- Administration, Mail server: the outgoing mail Hearth sends itself
  (invitations, sign-in codes, shares by mail, reminders, the weekly
  summary) as the deployment set it: server and port, encryption, user,
  whether a password is set (never the password) and the sender, each
  with the setting it comes from. Read-only: the settings are MAIL_* in
  the deployment and the password a secret file. Send test mail sends a
  short message to an address (the admin's own by default) and shows
  the server's own answer, "250 2.0.0 Ok: queued as ..." or its
  refusal with the step, code and words; placeholder addresses are
  refused. Mailboxes and the mail policy are linked from there.
- All mailboxes together or one at a time, from the Mailboxes list in the
  sidebar or, on a phone, the mailbox sheet behind the avatar in Mail's
  header. The folders (Inbox, Starred, Sent, Drafts, Archive, Junk,
  Trash) apply to what is selected; each mailbox has its own colour,
  shown on its rows in the combined inbox and changeable in Mail
  settings.
- Conversations; stars, archive, junk, move; keyboard shortcuts.
- New mail arrives by itself, through Hearth's one live stream: the server
  follows every mailbox (JMAP push, IMAP IDLE), so the unread count in the
  launcher works on every screen, and desktop notifications reach the
  browser by Web Push even with no Hearth tab open.
- Drafts save themselves; Send can be undone for five seconds; replies come
  from the address the mail was sent to, new mail from the selected
  mailbox (with All mailboxes, the native one).
- A composer like Outlook's: fonts and sizes (and your own default),
  text and highlight colours, bold, italic, underline, strikethrough,
  alignment, headings, bullets and numbering with indent, quotes, links,
  tables with rows and columns added and removed, pictures in the text
  (pasted, dropped or from Files, resized by a handle), clear formatting,
  undo and redo. Pasting from Word or Google Docs keeps the structure and
  drops the clutter. Messages go out as plain, standard HTML with inline
  styles and pictures inside the message, plus a plain-text version.
- Write in a corner window, the full window, or a window of its own
  while you read other mail.
- A signature for each address you send from, with formatting and a
  picture; added to new mail, to replies and forwards, or both, above or
  below the quoted message, and swapped when you change From.
- Send later, snooze and "remind me if no reply" run on Hearth's scheduler,
  to the second, with every browser closed.
- Attach files from Files without downloading them first, send large files
  as share links, and save attachments into Files.
- Meeting invitations show as a card with the people and clashes with your
  calendar; Accept, Maybe and Decline put the event in Hearth Calendar and
  answer the organiser from your mailbox. Add to calendar for bookings and
  appointments a message mentions, with Join for a video meeting link and
  "In your calendar" once the event is there; a deadline ("expires on",
  "due by") becomes a task or a reminder at that time.
- Invitations you send go from your own Hearth Mail mailbox, in your
  name (iMIP: Gmail, Outlook and Apple Mail show Accept and Decline), with
  updates and cancellations; answers that come back are put on your event
  by themselves. Invitations that reach your mailbox go into your calendar
  unanswered (from people you know, always or never), updates and
  cancellations follow; mail failing DMARC is never acted on.
- Recipients come from the directory, Hearth Contacts and Other contacts
  (the people you write to, kept from your Sent mail, managed in Contacts,
  Other contacts); a mailbox's existing Sent mail is read once when it is
  connected (recipients and dates only), so people written to before are
  suggested too; a sender's signature can fill in a contact card after
  you check it.
- A name in a message (From, To, Cc, Bcc, Reply-To) opens the person's
  card: the full address, Copy address, New message, Add to contacts or
  Open contact, and Search mail. A recipient chip in the composer shows
  the address with Copy address.
- Out of office, rules and blocked senders (Sieve) where the server offers
  them; one-click unsubscribe; print.
- Search by words and by meaning, fused into one ranking; similar
  messages; mail in Hearth's search box and in the one search of
  everything ("Search everything" below).
- mailto: links anywhere in Hearth open its composer with every field the
  link gives (RFC 6068), and Hearth can be the browser's handler for them.

Mail is part of Hearth's one search index, like files: on for everyone,
and each person can switch the search of their own mail off in Settings,
Search, which takes it out of the index at once. A mailbox is found only
by its owner.

Planned, not built: native integration with Hearth Mail, the suite's
mail server. Phones
get calendars and contacts from Hearth through Hearth Mail's ActiveSync.
Recipients and the directory come from Hearth Contacts on every client,
and mail joins Hearth's shared search
([the plan](docs/mail-integration.md)).

Built on Hearth's side: mail programs sign in with a Hearth app password
made for Mail (Settings, App passwords). Hearth Mail asks Hearth whether
the password is the mailbox owner's (`POST /internal/mail/auth` on the
internal listener; the owner is the member whose Hearth Mail mailbox it
is, never someone whose account address it merely is); the account's own password is never accepted, wrong
tries are held back as everywhere else in Hearth, each program's sign-in
is in the audit log once a day with its protocol and address, and a
revoked password is refused at the next question.

### Hearth Mail's admin console

No console ships with Hearth Mail since 2026-12-06 (its wire names changed
and upstream's console does not speak them): mail is administered from
Administration here, with the mail server's administrator API key as the
emergency way in. What follows describes the sign-in Hearth still offers
to a console built for Hearth Mail's names; it waits to be removed
(docs/todo.md).

Hearth's admins open the mail server's own admin console from
Administration, Mailboxes, Domains (Server console) and are signed in
there with no second sign-in. Nobody else reaches a page of it.

- The console's site is behind Hearth: the reverse proxy asks Hearth
  before serving any of it (forward_auth to `GET
  /api/v1/admin/forward-auth`). Hearth answers by its own session, on
  every request: signing out of Hearth, or no longer being an admin,
  closes the console at once. When Hearth cannot be asked, nothing is
  served.
- Server console asks for a one-time ticket (your password again when it
  was last confirmed more than CONFIRM_MINUTES ago) and sends the browser
  to the console's host, where the ticket becomes a cookie for that host
  alone. The cookie names the Hearth session and never holds it; Hearth's
  own cookie never reaches the console's host.
- No second password: the mail server sends the console's sign-in to
  Hearth, and Hearth answers, only for an admin who came in through the
  button, with a statement signed with its Ed25519 key: good once and for
  60 seconds, for this one sign-in request, naming the mail server
  administrator account in MAIL_CONSOLE_ACCOUNT. The mail server checks
  it and signs the console in. The mail server's own password page is
  refused for the console, so the two ways are never open together.
- The console's session with the mail server lasts one access token (an
  hour by default) and cannot be renewed without Hearth, so it ends
  within that time of the Hearth session ending. The console's pages
  themselves close at once.
- Each opening and each sign-in is in Hearth's audit log
  (admin.mail_console_opened, admin.mail_console_signin with the account
  and the statement's id); the mail server logs the sign-in with the same
  id.

Setting it up (example hosts; the console has a host of its own):

1. Make the key pair. The private key stays with Hearth, the public key
   goes to the mail server:

       openssl genpkey -algorithm ed25519 -out mail-console.key
       openssl pkey -in mail-console.key -pubout -out hearth-console.pub

2. On the mail server: `HEARTH_MAIL_CONSOLE_SIGNIN=hearth`,
   `HEARTH_MAIL_ADMIN_URL=https://mail-admin.example.org`,
   `HEARTH_MAIL_CONSOLE_HEARTH_URL=https://hearth.example.org` and
   `HEARTH_MAIL_CONSOLE_HEARTH_KEY_FILE` (the public key). Hearth Mail's README
   and its deploy/compose/README.md have the details.
3. In Hearth: `MAIL_CONSOLE_URL=https://mail-admin.example.org`,
   `MAIL_CONSOLE_ACCOUNT` (an administrator account on the mail server, by
   its address) and `MAIL_CONSOLE_SIGNING_KEY_FILE` (the private key).
4. The console's site in the reverse proxy (Caddy), and nothing else
   publishing the console's pages:

       mail-admin.example.org {
           # The ticket from Hearth's button becomes the gate's cookie.
           handle /.hearth/enter {
               rewrite * /api/v1/mail-console/enter
               reverse_proxy hearth:8080
           }
           handle {
               # Hearth is asked before anything else is served.
               forward_auth hearth:8080 {
                   uri /api/v1/admin/forward-auth
                   @closed status 401
                   handle_response @closed {
                       redir * https://hearth.example.org/admin/mailboxes 302
                   }
               }
               # Hearth's signed statement goes to the mail server.
               handle /.hearth/authorize {
                   rewrite * /login
                   reverse_proxy mail:8080
               }
               handle {
                   reverse_proxy console:8080
               }
           }
       }

Start the mail server first, then Hearth, then load the proxy's site.
Without the three MAIL_CONSOLE_* settings Hearth shows no button and
signs nothing.

## Talk

Hearth's own chat, encrypted on the device (phase 9; the plan is
docs/plans/talk.md, the formats docs/talk-format.md). The encryption has
not been reviewed by an outside party yet.

- Direct chats and groups between people with accounts on this Hearth,
  guests included; a group's owner, renaming, adding and leaving.
- Conversations that start with nobody else in them: a name, a
  description and a picture, people added later. Note to self, a chat
  with yourself for notes and pictures.
- Open conversations: listed in Browse for everyone in the organisation,
  or for one team, to join by themselves; and a conversation link any
  signed-in member can join by. Those who join read the history from
  before, without waiting for a member to be online (the conversation
  keeps a sealed copy of its keys while it is open or has a link; each
  release is in the audit log).
- Messages are sealed in the browser by Hearth's crypto core (Rust, as
  WebAssembly, in a worker) and opened there; the server stores and orders
  sealed bytes only.
- Two kinds of chat ([plan](docs/plans/talk-standard.md)): Encrypted, as
  above, and Standard, which the server can read. Direct chats start
  Encrypted, groups and conversations Standard; the kind is chosen when
  the chat is made and never changes. Two people can have one direct
  chat of each kind. Standard chats get search across
  chats on the server, full history for whoever joins, guests by link
  with no account (a name, then read and write; a new link shuts them
  out), and the Copilot answering on the server, with a Draft reply
  action on any message. A call in a Standard chat is not encrypted
  against the server either: its key travels in the chat, which the
  server can read. A device remembers each chat's kind, so an Encrypted
  chat stays Encrypted there whatever the server says later.
- Only a message's writer edits or deletes it. A guest's account can be
  in a group but does not rename it or change its picture.
- Meetings for events and bookings, as Teams' meetings: an event's "Add
  Talk meeting" switch, or a booking page's "Talk meeting for each
  booking", makes a meeting whose link (/meet/<token>) goes into the
  event and the invitations. Meetings are not in anyone's chat list; the
  link is the way in. People signed in here join as themselves, anyone
  else types a name and joins as a guest. The organiser and the people
  the event invites who have accounts here come straight in; anyone else
  waits in the lobby until one of them lets them in, unless the
  organiser turns on "Let people in directly". A meeting has its own
  chat during the call, sent between the browsers in it over LiveKit's
  data channel: the server keeps none of it, and it is gone when the
  call ends; someone who comes in late gets what was said so far from
  the others. The link works from the moment
  it is made until an hour after the event ends, or a time
  the organiser sets; moving the event moves it, and cancelling or
  deleting the event ends it. When it ends, its call closes and
  everything in it is deleted; only its title and times are kept for 30
  days so the link says "This meeting has ended". A meeting's call is not
  encrypted against the server (media is encrypted between each browser
  and Hearth's LiveKit).
  With Hearth Talk installed on a phone, the meeting's link opens in the
  app and is joined there the same way (the association files name Talk
  for /meet/ alone).
- Breakout rooms in a group's or a meeting's call: the host (whoever
  started it, the chat's owners, a meeting's organiser and invited
  people) splits the call into rooms by hand or at random, places people
  who come late, visits any room, sends a message to every room, sets a
  timer and brings everyone back; the timer's end brings everyone back
  by itself. Each person can only enter their own room. The Hearth Talk
  apps follow the split.
- A whiteboard in any call: pen, shapes, text and eraser, drawn live by
  everyone in the same room of the call, beside the videos or full view.
  Undo takes back your own strokes; the host can clear it. Save keeps it
  as a whiteboard document in the chat's folder and posts it in the chat
  (a meeting's call downloads it). In an Encrypted chat the drawing and
  the host's messages are end-to-end encrypted. The Hearth Talk apps
  show the board.
- Mute: a person mutes a chat for themselves on every device (the web
  and the Hearth Talk apps); its messages and thread replies bring no
  notification, calls still ring.
- Hide chat: a direct chat or Note to self leaves the person's list on
  every device until the next message or call in it.
- Pinned messages: any member pins a written message for everyone in the
  chat (`/talk/rooms/{room}/pins`); the list hands each pinned message
  over as stored, so it stays sealed in an Encrypted chat, and a message
  deleted for everyone loses its pin. Pin and Unpin are in a message's
  actions on the web and in the Hearth Talk apps; the pinned bar under a
  chat's name shows them, live for everyone in it.
- Nothing to manage: signing in on a new device opens every earlier
  message, with no key, recovery phrase or device check. By default Hearth
  keeps a sealed copy of each person's key (TALK_SEALED_COPY_DEFAULT), so
  any sign-in works, after an admin password reset too; each release of it
  is in the audit log.
- People added to a group read its history from before they joined.
  Someone added before they first opened Talk gets the keys from the next
  member's device that is online.
- Live delivery, typing and presence (online, away, last seen) over the
  one event stream; switches in Settings, Talk for online status, last
  seen and typing, and "Require two-factor to open messages".
- One order per chat, a message sent twice stored once, messages written
  offline sent on reconnect, read state shared by all of a person's
  devices.
- Threads: reply in a thread from any message, or start one with a title
  from the composer's + menu; replies open in a panel beside the chat (a
  page on a phone) and never count as the chat's unread. The Threads view
  at the top of the chat list lists the threads you are in with their
  unread replies, and a burst of replies brings one notification.
- Send later: the send button's menu sends a message later today,
  tomorrow at 9:00, on Monday or at a time you choose, in your own time
  zone (Settings). It is sealed on your device when you write it and sent
  by the server at that time, also after a restart. Scheduled messages
  can be edited, sent now or deleted.
- The composer's + menu: upload from the device (sealed on it, up to 25
  MB each; larger files go to your Talk folder in Files and are shared),
  share from Files (an ordinary share with the chat's members, shown as a
  card), a new document, spreadsheet, presentation or text document and
  a new whiteboard (made in Files under Talk/<chat>, shared with the
  chat's members to edit, and opened over the chat, which Back and Close
  return to), Create a thread and the smart picker. A file's card opens
  the file over the chat for every member.
- Voice messages: the microphone in the composer records one, sealed like
  any file, with its waveform and a playback speed of 1x, 1.5x or 2x.
- The smart picker ("/" in an empty composer, or the + menu): GIFs and
  stickers, an AI picture from the admins' image model (under the
  organisation's AI policy), a link to a section of an office document,
  files, Talk conversations, Notes pages, Deck cards and Spaces' pages,
  each put in as a card. An AI picture can be minimised while it is made,
  with a small chip in the chat to open it again.
- The chat's details list its Media (a grid, Show all media), Files and
  Voice messages, opened on your device.
- A message's actions (React, Reply, Reply in thread, Copy) on anyone's
  message: on hover, a right click, a tap or a hold on a phone. Delete on
  your own messages, in Encrypted and Standard chats: asked once, then
  gone for everyone, at once on every device.
- Replies quoting a message (Reply on a message, or a swipe to the right
  on a phone), favourites listed first, and Find in chat.
- Reactions: any emoji on a message, from a quick row or the full emoji
  picker, shown live to everyone in the chat and taken back with a second
  press; sealed like messages, and never counted as unread.
- An emoji picker in the composer: every emoji of Unicode 15.1 by group
  and by name, recent ones first.
- GIFs and stickers from GIPHY (an admin switch, with GIPHY_API_KEY), and
  sticker packs an admin uploads; a pack's sticker is sealed on the device
  and sent like a picture.
- Sticker packs from Telegram: paste a pack's link in the Stickers tab
  and the server brings it in once for everybody (with a bot token,
  TELEGRAM_BOT_TOKEN), converting every sticker, animated and video
  ones too, to a WebP picture any browser or phone shows as an image.
  Each person adds packs to their own picker, orders and removes them;
  recent stickers first, search by emoji or its name; a sticker is sent
  with one tap and drawn without a bubble; animated ones play only
  while on screen. Admins see every pack with its size, can add a pack
  for everyone (in every picker, each person can hide it) and can
  remove it (docs/talk-stickers.md).
- xkcd: "/xkcd" with a number or words (title, alt text, transcript), or
  the picker's xkcd tab, posts the comic as a card with its picture, alt
  text and a link; the index is refreshed daily from xkcd.com.
- A file's own chat: Chat in a file's row menu or details (Files; Office
  documents use the editor's own chat and comments) opens that file's
  room, sealed like any chat and listed in Talk under the file's name; anyone who can read the file
  can join it, and reads its history once a member's device shares the
  keys. Membership follows the file: whoever can no longer read it (the
  share taken back or expired, out of the team, group or team folder,
  switched off, the file deleted or moved away) is taken out, and the
  next message goes under a new key they never get. A daily check
  (talk.file_access_sweep) catches anything else.
- Bots in Standard chats: webhooks that post into a chat from another
  service through a secret address, outgoing bots that are sent each
  message (signed with HMAC-SHA256) and answer in the chat, `/poll` with
  votes as reactions, and `/remind` for you or the chat. Admins manage
  bots, their chats and limits in Administration, Talk; group owners add
  webhooks and allowed bots in the chat's details.
- Voice and video calls from any chat or conversation, one person or a
  group: mute, camera off, switching between a phone's cameras, sharing a
  screen from a computer, raising a hand, choosing the microphone, camera
  and speaker, a speaker view and a grid (in pages of nine on a computer
  and four on a phone, whoever speaks always on the first), and a small
  call in the corner while reading other chats or apps. A call rings on
  every Hearth screen of the others (with a browser notification by Web
  Push when no Hearth tab is in front, and a notification under the
  bell); a call going on shows
  in the chat with who is in it and Join, and each call leaves a line
  (answered and how long, or missed). Media is encrypted end to end with
  LiveKit's frame encryption under a key sealed into the chat like a
  message; someone taken out of the chat during a call is taken out of
  it and the others move to a new key. Hearth's own LiveKit carries the
  media (deploy part `calls`), with TURN over TLS on port 443 for
  networks that allow nothing else.
- A shared screen can carry its sound in Chrome and Edge (a tab's, or
  the whole system's where the browser offers it): sent as the share's
  own sound track, taken without echo cancelling, noise suppression or
  gain control and sent as music (stereo, 64 kbit/s, after speech), never
  played back to the sharer, marked with a speaker on the shared screen,
  and stopped with the share. Firefox and Safari share the picture only.
- Calls that stay up: the call shows Reconnecting when nothing has come
  in for a few seconds, and a broken connection is mended meanwhile
  (LiveKit's own repair, then the page joining the
  same call again for up to 90 s, microphone, camera and a shared screen
  as they were); a reload comes back into the call by itself; when a
  device goes (a headset pulled out) the default one takes over; speech
  goes before video when bandwidth is short; a weak connection shows on
  its tile. A direct call nobody answers stops ringing after a minute on
  the server whatever became of the caller's page.
- The Copilot in a chat: off by default, let in from the chat's details
  (either person of a direct chat, a group's owner) and marked in the
  chat's header for everyone. "@Copilot" followed by a question or
  "summarise" gets an answer in the chat. Only the asking member's device
  opens the recent messages (at most 50) and hands them to the Copilot
  for that one question; nothing is kept. In a chat it is not in,
  "@Copilot" sends nothing anywhere.

## Dictate

Voice typing, as in Word: press the microphone beside a text field and
speak.

- Words still being heard show grey at the cursor and turn black when
  final.
- Spoken commands: "new line", "new paragraph", "full stop", "comma" and
  "question mark".
- In mail compose, file comments, task notes, event descriptions and
  Notes pages.
- Settings, Dictate: the spoken language and the speech model (the
  admins' default or another, such as deepgram-nova-3-medical for
  medical words). Administration, Dictate: the default model, one stored
  setting (groq-whisper-large-v3-turbo until changed).
- The models offered are the ones LiteLLM lists for speech to text.
- The browser cuts speech into short pieces at pauses and sends each to
  Hearth, which passes it to LiteLLM's /audio/transcriptions; nothing goes
  to a provider directly, and the LiteLLM key stays on the server.
- No audio is kept: each piece lives in one request's memory.
- A refused microphone or a failing model is said plainly beside the
  button.
- The delay from the end of speech to the final words is about 0.7 to
  0.9 seconds with groq-whisper-large-v3-turbo: half a second of quiet to
  tell the sentence is over, then the model.

Dictate needs LITELLM_URL and LITELLM_KEY_FILE; without them the
microphone is not shown.

## Reader

A reading view for EPUB books and PDFs, and a player for audiobooks, at
/reader/<file id>.

- The bar: back, the title with the chapter or page and the percentage,
  then Contents, Find, Highlights, Text and display, Read aloud and More
  (Bookmark, All highlights, Show in Files). Text and display opens
  under its button, a sheet on a phone; changes apply at once.

- EPUB books open in it from Files; PDFs from their workspace. The
  Library (in Files' navigation) lists what one has opened: Continue
  reading on top, then everything latest first, with each book's cover,
  title and author, how far one is and how many highlights; All, Books
  and PDFs narrow it, and so do one's own shelves (Shelves makes them). A
  PDF's cover is its first page.
- Library's search: the list narrows as one types (title, author, file
  name, shelf), and In the text lists where the words are inside one's
  books and PDFs (the content index, which reads EPUB books chapter by
  chapter as well as PDFs page by page); a place opens the reader there
  with the words marked.
- A highlight opened from Highlights opens its book or PDF at it and
  flashes it once; Library and Highlights ready the reader while they
  sit idle, so opening one starts at once.
- Links to a place: /reader/<id>?page=N (a PDF), ?chapter=N with
  &fragment=<id> (a book), ?q=<words> marks words there, ?mark=<id> opens
  at a highlight. Following a link does not move one's saved place until
  one reads on.
- Where one is in each file is kept per person and the reader goes back
  there on every device, to the page and how far down it (in a book, the
  first words on screen); it is saved as one stops scrolling and at once
  when the tab is hidden or closed. The bar shows the chapter or page
  and the percentage.
- Find: words or a quoted phrase in the book or PDF being read, every
  place listed in order with the words around it; a result goes there
  and marks the words, and the find bar keeps the count with previous
  and next over the page. Searched on the server (a PDF through the
  content index, once it has read the file; every page is read); a PDF
  not read yet is searched in the browser, page by page, the first
  places shown as they are found.
- Highlights in five colours, as a highlight, an underline or a
  strike-through, and notes on them: select text and the selection bar
  offers the colours, the style, Note, Look up, Copy and Read from here. They are one's own, kept in Hearth's database and never
  written into the file or shown to anyone else; the side panel lists
  them and goes to each. Bookmarks keep places to come back to.
- Look up: select a word or a phrase and press Look up on the selection
  bar. A word (or a set phrase such as "look up") shows its definitions
  by part of speech, with an example, from Open English WordNet, then
  its words in Spanish, French or English from Wiktionary, by sense,
  with Copy. Inflected words find their headword ("ran", "geese",
  "casas"). A longer selection, or a word the dictionary has no
  translation for, is translated by the server's LibreTranslate,
  sentence by sentence as it comes back. The language chosen last is
  kept per person; a book's own language is not offered. A popover by
  the selection on a computer, a sheet on a phone. The dictionaries are
  on the server (`hearth dict import`); what one looks up is neither
  kept nor logged.
- Highlights (Files' navigation, under Library): every highlight in every
  book and PDF, newest first, found by its words or note and narrowed to
  a colour; each opens its file there. Export one file's highlights or
  all of them as Markdown, CSV or JSON, or as a new page in Notes.
- Books: the table of contents, chapter by chapter, Auto (light or dark
  as Hearth is, the default), light, sepia or dark, text size, column width, typeface (the book serif, Literata, a sans
  serif, Atkinson Hyperlegible), line spacing and margins, scrolled or in
  pages turned with the arrow keys, a tap near either side or a swipe. The book's chapters are cleaned on the
  server (no scripts, forms, styles or outside pictures) and shown in
  Hearth's own reading column.
- PDFs: every page at its own size and turn, drawn as it comes near the
  screen and let go when far away, with selectable text and the same
  colours; read dark, the page is inverted and its photos keep their own
  colours (a scanned page of print goes dark with the text); the PDF's
  outline is its Contents.
- Zoom on PDFs: zoom out, the zoom menu (Fit width, Fit page, 50 to
  400 %) and zoom in, in the bar (in Text and display on a phone); Ctrl
  or Cmd with + - 0 or the wheel, a trackpad's pinch, two fingers' pinch
  (with a pan as one pinches) and a double tap, to the column tapped and
  again back to Fit width. The point under the fingers or the cursor
  stays put, highlights and selecting stay on their words, and the zoom
  is kept per file with one's place. Past the canvas limit (16.7 million
  pixels, iPhone and iPad Safari's) the part of the page on screen is
  drawn sharp over the rest, so a page at 400 % is as crisp as at 100 %.
  The same in the native apps' web views.
- Read aloud: from the first sentence on screen, sentence by sentence,
  going on with the screen locked or the app in the background, with the
  book and its controls on the lock screen and headphones (the system's
  media player); the sentence being read marked on the page, with pause, skip, stop and
  speed. While it reads, a click or tap on any sentence reads from
  there; Read from here on a selection starts from that sentence.
  Multi-column PDFs are read column by column, whatever order the file
  stores its text in. The words go to Hearth, which passes them to
  LiteLLM's /audio/speech; nothing goes to a provider directly and
  nothing is kept.
- Settings, Reader: one's own speech model, voice and speed.
  Administration, Reader: the default model and voice
  (openrouter-kokoro-82m-tts with af_heart until changed). The models
  offered are the ones LiteLLM lists for speech. For Kokoro, OpenAI,
  Deepgram Aura 2, Orpheus, Sesame and Gemini speech models the voice is
  picked from a list, with Play sample; for any other model it is typed,
  and Save tries it once and refuses a voice the model does not take.

- Audiobooks: an .m4b file opens as one from Files; a folder of audio
  files (MP3, M4A, M4B, Ogg, Opus, FLAC) becomes one with Add to Library
  on the folder. The files directly inside the folder are its parts, in
  the order of their track tags when every file has a track number and
  no two clash, otherwise in the natural order of their names.
- The book's screen: cover, title, author, narrator and length; play and
  pause, back 15 s and forward 30 s, a line to seek along, speed from
  0.5× to 3× with the pitch kept, volume, a sleep timer (minutes, or the
  end of the chapter), the chapters with the one playing marked (an
  .m4b's own, or one per file), and bookmarks at a time with a note.
- Audio is streamed from the files as they are, in ranges, so seeking
  fetches only what it needs; nothing is transcoded. A format the
  browser cannot play (Ogg, Opus: not in Safari before 18.4) is said so;
  copy-protected books are refused.
- The place is kept per person and book, saved while listening and on
  pause, and picked up on another device; a device that plays again
  goes to where another got to. The speed is kept with the place.
- Keyboard media keys, headphones and a phone browser's lock screen show
  the book, its author, cover and chapter, with play, pause, the two
  skips, previous and next chapter and seeking (the Media Session).
- A small player stays at the foot of the window while one moves around
  the Reader and the rest of Hearth; a page load ends playing, the place
  kept. Read aloud and an audiobook never talk at once: starting
  one stops the other.
- Tags, lengths and chapters are read by Hearth itself in small bounded
  pieces (internal/audiometa), never by a program started on the file,
  and kept until the files change.
- For apps: the Library, a book's tracks and chapters, its audio with
  ranges, its cover and its place are in the API (the manual's "The
  HTTP API", Audiobooks).

Read aloud needs LITELLM_URL and LITELLM_KEY_FILE; without them its
button is not shown. Look up's definitions and words need the
dictionaries imported once:

```
hearth dict import wordnet english-wordnet-2025.xml.gz
hearth dict import wiktionary-en --version 2026-10-30 kaikki.org-dictionary-English.jsonl.gz
hearth dict import wiktionary-es --version 2026-10-30 kaikki.org-dictionary-Spanish.jsonl.gz
hearth dict import wiktionary-fr --version 2026-10-30 kaikki.org-dictionary-French.jsonl.gz
```

(the files as published by
[Open English WordNet](https://github.com/globalwordnet/english-wordnet/releases)
and [kaikki.org](https://kaikki.org/dictionary/); `-` reads one from
stdin). Phrases need LIBRETRANSLATE_URL. Administration, Reader shows
which dictionaries are in and whether the translation server answers.
Only people who can read a file can open it in the reader.

## PDF

A workspace for PDFs, at /pdf/<file id>: PDFs open in it from Files (the
plain viewer is used when the server has no PDF engine). /pdf lists the
PDFs one worked on lately and the tools that start without a document.

- View: pages drawn as they scroll into view, search with every match
  marked, zoom, page numbers, thumbnails.
- On a phone the tools are one row that fits the screen: Select, Edit
  text, Annotate (highlight, draw, text box, stamp, comment), Sign and
  Pages, with Save; the rest is under More. In the Hearth app the app's
  own bar shows the file's name, so the page has no title row.
- Comment and mark up: highlight, draw, text boxes, picture stamps and
  comments; fill in forms on the page. Save writes them into the file as
  its next version; the earlier one stays in the version history.
- Pages: pick pages (shift-click for a run), turn, delete, move (drag a
  thumbnail, or Move to), insert a blank page or another PDF's pages, copy
  pages into a new PDF, split every few pages, before picked pages or into
  ranges, reverse their order, crop them (a box drawn on a page, or
  margins in millimetres; Uncrop shows the whole page again), turn their
  content by any angle (shrunk to keep the whole page, or not), fit them
  to A4 or Letter (the whole page, or filling the sheet), with links,
  comments, form fields and bookmarks moving with the content, and find
  the blank pages (scanned blank pages too), picked for a look before
  they are deleted.
- Marks on the pages: a watermark (text in any script, or a picture; its
  opacity, angle and size, on top of the page or behind it), a header
  and footer (left, centre and right, with the page number, the page
  count and the date), page numbers (position, format such as "Page 1
  of 9", first number, all pages or all but the first). Undo takes each
  back; Remove all takes the file's marks of that kind away.
- Document: the title, author, subject and keywords, edited; the
  bookmarks (added at the page in view, renamed, moved up, down, in and
  out, pointed at another page, deleted); attachments added from Files,
  saved to Files and deleted.
- Edit: one mode, no choices to make first. Click text to edit it, click
  a picture to select it, click an empty spot to type new text there (in
  the family, size and colour of the text nearest to it). Undo and redo
  cover every edit.
- A line that grows longer stays one line: its box widens into the free
  room beside it (both ways for centred text), and the handles on the
  box's sides widen or narrow it by hand; it wraps only where there is
  no room, and Shrink to fit stays a choice.
- Stamps: Approved, Draft, Confidential and the other standard stamps,
  or a picture from Files, placed where you put them and sized by their
  corners.
- Edit text in place: click into a paragraph and type, as in a word
  processor: the caret lands where one clicks, selection with the mouse
  and the keys, copy and paste, bold and italic where the document has
  those faces, undo and redo. Text rewraps inside its paragraph's width
  and the paragraph grows or shrinks downward; nothing else on the page
  moves. If it would run into the text below, it says so and offers to
  shrink it to fit or keep it. The paragraph keeps its own fonts, sizes,
  colours and spacing; letters its font lacks are asked about at the
  paragraph. Each paragraph is saved when one leaves it, as an update to
  the file, after a check that nothing outside it moved and that it reads
  back as typed; a save that fails the check changes nothing. Phones
  edit the same way, in place: a tap opens the paragraph where it is,
  with the keyboard; text too small to edit with a finger is zoomed in
  to, no wider than the screen, the line being edited stays above the
  keyboard, and a slim bar on the keyboard has Cancel, Bold, Italic and
  Done. Two fingers zoom the pages in and out, the tools and the bar
  staying as they are. Save saves an open paragraph's changes too.
- Pictures: a selected picture is moved by dragging it and resized from
  any of its four corners (mouse, finger or pen; the arrow keys move it
  too), cropped with its own handles, turned, flipped, replaced (the new
  picture keeps its own shape, upright, centred in the old one's box) or
  deleted; Add a picture places one in its own shape, ready to move. The
  picture's own data is never stored again: moving, resizing and
  cropping change only where and how much of it is drawn.
- Search finds words across the document in the browser; text is changed
  where it is clicked. Scanned pages have no text to edit until their text is recognised; a full-page scan is the
  page itself, so a click on it adds text.
- Prepare form: a row of field kinds across the page (text, date, check
  box, radio, drop-down, signature, initials, date signed); choose one
  and click where it goes, or drag its box. Fields are named from the
  label printed beside them, moved and resized by their handles or the
  arrow keys, duplicated, aligned, made required, given choices and a
  text size in a small popover. Find fields proposes the blanks of a
  printed form (lines, boxes, check boxes, signature lines) to keep or
  leave out. Rules for a text field (any text, a number with decimals
  and a range, a date in a chosen format and range, an email address, a
  pattern; most characters, most words; required) are written into the
  PDF as Acrobat's own format and validation scripts and MaxLen, so other
  readers enforce them too; Hearth's filler keeps to them while typing
  and Save refuses a wrong value. A signing request's text fields take
  the same rules: chosen by the sender, written into the PDF with the
  field, and kept by the signer's page and the server. Preview tries the form; Send for signature hands it to
  Request signatures. New PDF form in Files starts one from a blank page
  or from a PDF or document.
- Fill & Sign: a PDF that asks for something says so in a bar ("This
  document has 3 fields to fill and 1 place to sign"). Fill & Sign leads
  through it, required fields first, then in reading order: each field
  focused in turn, Next and Previous, and at the foot of the screen on
  phones, above the keyboard. Places to sign take a saved signature or
  initials or one drawn there; dates default to today, names to yours.
  Every place is a suggestion that can be moved, resized or skipped.
  A tick, a cross or a dot can be put anywhere on a page (a box the form
  prints without a field), moved, resized or removed, and is saved on
  Done as part of the page. A signature field of the form's own takes
  the signature in the field itself.
- Protected forms: a PDF's own security settings are kept to one kind of
  change at a time, as its permission flags say. A form locked against
  changes that still allows filling and signing is filled and signed in
  Fill & Sign and saved with its protection untouched; tools it does not
  allow (marks on the page, comments, editing, page changes) stay in
  place, dimmed, and say why when pressed.
  Places are found in form fields and signature fields, and in flat and
  scanned documents from their labels ("Signature", "Date", "Print name",
  "Initials", in English and the main words in German, French, Spanish
  and Portuguese) and the lines and boxes beside them; a scan's labels
  are read from its recognised text, and a scan without any offers
  Recognise text in the bar (only for scanned pages, never for the
  charts, figures or logos of a document of text; closed once, the bar
  stays closed for that document in that browser). Each document is
  analysed once in the background when it is uploaded (a copy or an
  unchanged file is not analysed again); placing writes an update to the
  file, so its pages keep their structure.
- Redact: boxes, words and phrases, and patterns (email addresses, phone
  numbers, dates, card numbers, IBANs, US social security numbers), with
  the matches shown first. What is under them is removed from the file,
  not covered, into a new file "name (redacted).pdf" (the original's
  versions would still hold it); the saved file is read again and every
  check is listed, and nothing is saved if anything readable is left.
  Optionally also removes metadata, bookmarks, attachments and hidden
  text.
- Recognise text (OCR) on scanned pages, so they can be searched and
  their text selected; the pictures stay as they are. It runs in the
  background, with a notification when it is done. Read by Hearth's own
  reader, Google Cloud Vision, or Mistral OCR (text only), one setting
  for all recognition (OCR_PROVIDER). Columns are read in
  order, and the words of a page photographed at an angle follow its
  lines. English.
- Make smaller (keeping the quality, or with smaller pictures for
  phones); the result is kept only when it is smaller.
- Passwords: a protected copy next to the PDF (AES-256; a password to
  open it, and printing, changes and copying restricted under a
  permissions password). A PDF with a password opens to a password
  field that removes it, as its new version. Restrictions are lifted
  only with the permissions password.
- Export to Word, PowerPoint, RTF, HTML, Markdown or plain text, next to
  the PDF; pages to pictures (PNG, JPEG or WebP at 72, 150 or 300 dpi:
  one page as the picture, more as a zip); print layouts as a new PDF
  (2, 4, 6, 9 or 16 pages to a sheet, or a booklet, on A4 or Letter).
- Remove comments and hidden data (metadata, attachments, form fields,
  hidden text and layers, bookmarks, links and scripts, private data),
  each kind listed with its count; Repair writes a damaged PDF anew from
  what can be read of it.
- Long jobs show how long they have been working and can be cancelled.
- Compare with an older version or another PDF: the pages side by side
  with the changed words lightly tinted and outlined, and the changes
  listed by page; two documents that share little are said to be mostly
  different instead of marked word by word.
- The PDF app (in the launcher, under Tools): the PDFs worked on lately,
  New PDF, Merge and Convert to PDF in its navigation, and Signing below
  them.
- New PDFs: blank, from typed text, or from pictures a page each (PNG,
  JPEG, HEIC, WebP, AVIF, TIFF, GIF, BMP; photos the camera stored turned
  are put upright) (Files' New menu, the PDF app). Merge PDFs in a
  chosen order.
- Convert documents, spreadsheets and presentations to PDF (the PDF tab of
  a file's details in Files, or the PDF app), through Hearth Office
  (OFFICE_JWT_SECRET). Every sheet of a workbook is printed, each within its print
  area. Off while Office is off.
- Links to the reader, signing and verifying for the open PDF.
- Text Hearth writes onto pages (added text, a new PDF from text, form
  values, comb fields and list boxes included) is drawn in its own
  script: Yoruba with its dots and tones, Arabic and Hebrew (right to
  left), Devanagari, Chinese, Japanese, Korean and emoji, from the fonts
  in PDF_FONTS_DIR as embedded subsets, so it can be copied and searched.
  Western European text stays in the standard fonts.
- Edited text keeps its font when the PDF carries only part of it: a
  letter the PDF's copy of Georgia, Times New Roman, Arial or another of
  Microsoft's core fonts lacks is written in the complete font from
  PDF_SERVER_FONTS_DIR (the Office core fonts on the server), not in a
  stand-in. Fonts not in that folder still ask before a similar face is
  used.

Everything that changes a file goes through the same checks as any other
change: people who can only read a file can view, search and export it
but change nothing. The tools run in Hearth's PDF engine (pdf/), one
limited process per job.

What an edit preserves:

- Everything outside what was edited stays where it was: the same fonts
  (embedded and subset fonts are reused, never swapped), positions,
  spacing, line breaks, colours, transparency, layers, links, bookmarks,
  tags, metadata and attachments.
- Edits, comments and form values are saved as an update appended to the
  file, so pages that were not touched keep their content byte for byte
  and existing signatures stay valid where the change is one they allow
  (comments, form filling).
- On a signed PDF, a change that would make the signatures invalid (page
  edits, text, pictures, fields, text recognition) asks first and is not
  saved without a yes.
- A typed letter the paragraph's own font has no glyph for is asked
  about at the paragraph: drawn in a similar font, or removed. The face
  of the text is never swapped silently.
- An edited paragraph wraps inside its own width: text never runs on
  into the next column or over what is beside it.
- Copying pages to a new PDF and splitting keep the document's
  information, metadata and tags; the copied pages are the originals.
- Make smaller, keeping the quality, stores pictures as they are; only
  "Smaller pictures, for phones" lowers their resolution.
- Redaction writes a new file and removes, besides what was marked, only
  whole glyphs the marks touch, drawings they touch (filled rectangles
  such as backgrounds keep their uncovered parts) and metadata that
  repeats removed text.
- Dynamic XFA forms open read-only: changing them would lose the form.

## Search everything

Hearth keeps one content index of the text of everything each person can
read: their files, what is shared with them, spaces' document
libraries and pages, Notes pages, and their mail. One search covers all
of it; each result says what it is and opens in its own app.

- Calendar events, tasks and contacts are in the same index: an event is
  found by its title, place, description or attendees, a task by its
  words, a contact by name, organisation, address, telephone number or
  note. Each hit says what it is and opens in Calendar, Tasks or
  Contacts. A calendar or address book shared with you is searched too;
  an event marked private is found by its owner only; subscribed
  calendars are not indexed.

- The header's search lists matches "In contents" beside names, with the
  matched words marked in the passage; a PDF opens at the passage's page.
  The header matches the words typed; the Copilot searches by words and
  meaning.
- The search page (/search) shows one group of results at a time (Files,
  Mail, In contents, Notes, Deck, References, Teams and people, Spaces,
  Passwords, Settings) with Load more, reached from each group's Show
  all in the header's search box. The term and the group are in the
  address, so back, forward and reloading keep them. Every group pages
  in its own query (Files by a keyset on name, time and id; the others by
  place in their ranked order), and the search API's routes take a
  `limit` and a `cursor` and answer with `next`.
- Spaces' published pages (pages, news, wiki) and the rows of tables (a
  space's lists and your own tables) are found the same way, by the
  people who may read them, and open in their space or table. Drafts and
  changes waiting for approval are never indexed.
- Two finders at once: the exact words (codes, invoice and part numbers,
  names, doses) in Postgres's full-text search, and the meaning (the same
  thing said in other words) through an embedding model, fused by rank.
- Search by meaning has a cutoff per embedding model: a part less similar
  to the question than that is not a match, so a question about nothing
  you hold finds nothing by meaning. Word matches are never cut.
- One vector collection for everyone, laid out by storage (a home, a team
  folder, a library): each storage's parts are kept together with a search
  graph of their own, and a search asks each place the person reads in,
  so searches stay fast as the number of accounts grows.
- Word, Excel, PowerPoint, OpenDocument, PDF, HTML, text, Markdown and
  code files are read on the server. PDFs of any size are read page by
  page where they are stored, every page for search by words (up to
  20,000 pages and 256 MB of text, far past any book; a long book's
  reading gets more time as it goes, an hour at most, and a file that
  runs out of time is listed in Administration with the reason); Office
  files over 40 MB are not read; of a larger plain-text file the first
  8 MB. A PDF page's text is the text the page shows: text drawn
  outside the page's visible area, or cut away where a page shows only
  its slice of a larger sheet, is not read as that page's.
- Scans and pictures are read by text recognition in the background
  (English; PaddleOCR's PP-OCRv6 models, columns in reading order), a
  page at a time, at the lowest processor priority and never while the
  server is busy, a few pages a minute by day and faster at night
  (Administration, Search index). A smaller, faster model reads while
  the server is loaded, and pages read by it or by the earlier reader
  are read again when there is room. Their words are found by search
  and read by the Copilot; the file itself is never changed. "Recognise
  text" in the PDF workspace still writes a text layer into a PDF, at
  once, when asked.
- Permissions are applied at every search, from what the person may read
  at that moment: a share withdrawn stops matching at once, and every hit
  is checked through Files before any of its text is shown. Counts and
  passages are never taken from what the person cannot open.
- Folders encrypted end to end are never indexed. Folders encrypted at
  rest are indexed (their text sits in Hearth's database). External
  storages are not indexed.
- Changes are indexed in the background, a few seconds after a save: the
  index follows the file system's change feed, so unchanged files are
  never read again, and a copy of a file is not read or embedded again.
  Existing files are indexed by a backfill that pauses while the server
  is busy and runs faster at night.
- Personal ranking: among results that match equally well, what you
  work with comes first: the documents you opened, edited or shared
  lately, and those from people you mail, meet or share with. Each count
  fades by half every thirty days. It is yours alone: only your own
  searches read it, nobody can list it, Settings, Search has a Clear
  button, and the administrators can switch it off for everyone, which
  deletes it.
- Settings, Search: folders of your own files kept out of search.
- Administration, Search index: on or off, the embedding model for search
  by meaning (Off, or one LiteLLM offers, with the number of parts to
  embed shown first) and its least similarity (filled in for models
  Hearth has calibrated), the backlog's pace by day and at night, the counts,
  the documents not indexed with the reason, "Read every file again", and
  Personal ranking on or off.
- The Copilot's search tool uses the same index (below).

## Copilot

An assistant across Hearth, in a panel beside any app (the sparkle button
in the header), and an app of its own: Copilot in the launcher, right
after Files (or the panel's "Open full screen" button), opens its screen
with the chat history and shared chats. It is listed for the people who
may use it: set up, switched on in Administration, and not for guests.

![The Copilot beside Files: "this folder" read after a Confirm, the answer citing both files](docs/screenshots/copilot-panel.png)

- Replies waiting in Drafts: with "Draft replies to new mail" on, each
  new message that needs an answer gets a short reply in Drafts,
  threaded to it, before it is opened. Newsletters, lists and no-reply
  senders are skipped; nothing is ever sent.
- It reads with your own permissions and nothing more: your files and
  those shared with you, your mailboxes, your calendars, address books
  and task lists and those shared with you, and the spaces you may read.
  Folders encrypted end to end are never read (Hearth cannot read them);
  the Copilot says so.
- Answers cite their sources with numbers in the text, 1, 2, 3 in the
  order the answer cites them, one number per source however often it
  is cited. Under the answer, one compact row ("6 sources", with the
  sources' kinds as small icons) opens into a numbered list of those
  sources: each one's kind (file, page of a book or PDF, note, mail,
  event, contact, task, space page, web page, PubMed record), title and
  place. The browser remembers, per answer, whether the list was left
  open. A number or a row opens the source at the passage cited: a PDF or book at the
  cited page with the words searched for marked, a message, an event or
  a note in its app, a web page in a new tab. On a computer, pointing at
  a number previews its source. Copy answer keeps the numbers and adds
  the sources as a numbered list with their addresses. A file's row
  ends in Show, which opens Files at its folder with the file selected;
  a cited event opens on its day with the event open.
- The Copilot always answers. When a question takes all of its steps
  (16), two minutes of searching, or more reading than fits, it answers
  from what it found, cites it, and says what it did not find and where
  it looked. Under such an answer, and under one that was stopped, cut
  off by a lost connection or failed, Continue carries it on from where
  it stopped without searching again. Long searches stay quick: what it
  has already read goes back to the model in brief.
- A connection lost while an answer is written (a phone locking, a
  change of network) does not lose the answer: the chat shows what the
  server saved, finished or with Continue.
- Chats name themselves: a new chat starts with its question's first
  words and is named by the model it answers with a little after the
  first answer. When the conversation moves to another subject, the chat
  is renamed the same way, and the history and the chat's heading change
  by themselves. A chat you renamed keeps your name.
- What the Copilot did on the way to an answer (its thoughts, the
  searches and reads) is one quiet line above it, such as "Searched
  PubMed, read 4 papers · 12 s", which opens into the full list of
  thoughts and steps. A step that failed is listed there, not in the
  line, unless the whole answer failed. While an answer is written, the
  line shows the step under way. The browser remembers, per answer,
  whether the list was left open.
- Answers are written in smoothly, word by word, and appear already
  formatted: a table shows up once its first row is whole and then grows
  a row at a time; code blocks, formulas, bold text and links appear once
  they are complete, never as raw Markdown.
- General questions get a direct answer from the model's own knowledge,
  whatever you have open; your files, mail and the rest are used only
  when the question is about them ("my files", "this folder", a named or
  attached file, the open document when you say "this", your own things
  such as "my sourdough" or "the trip I planned"). Things that
  change (news, prices, results) are searched on the web, studies and
  evidence in PubMed, when those are switched on. It knows today's date
  and time in your time zone.
- It reads the text of documents on the server: Word, Excel, PowerPoint,
  OpenDocument, PDF (through PDFium), text, Markdown, HTML, Typst, CSV,
  JSON, LaTeX, BibTeX and source code. Long files are read in parts.
- Books and long PDFs: name one ("in my history of Rome, what does it say
  about ...", "summarise chapter 12 of ..."), attach it, or ask from
  beside a book open in the reader or a PDF open in the PDF workspace,
  and the Copilot works on that file directly, whatever its length. It
  searches every page (by words everywhere, by meaning on the first 200
  pages), reads the pages or the chapter it needs, and finds chapters in
  the book's table of contents. Searches by words show the best pages
  first and find words however the page writes them (any case, accents,
  ligatures, a word broken by a hyphen at a line's end). A PDF not yet
  indexed is searched only in part (all of a short one), and the
  Copilot says which pages it searched. Each passage is cited by its
  page or chapter and opens there. EPUB books are read the same way.
- Pictures in books and PDFs: with a model that sees pictures, the
  Copilot also looks at the pictures on the pages it reads, each with the
  caption next to it.
- Actions are proposed, never done unasked: a draft in your Drafts folder,
  an event, a task, a new text file of any kind (Markdown, HTML, CSS,
  code in any language, CSV, JSON, SVG, LaTeX), a folder's files read for
  a summary; sending, replying to and forwarding mail (each with
  attachments from Files; a reply stays in its conversation), moving, archiving, trashing, marking and flagging mail;
  editing a text file (the changes shown line by line, the old text kept
  as a version), renaming, moving, copying, tagging, sharing (with people,
  groups, by mail or as a link with expiry and password) and deleting
  files to the trash; changing, moving and cancelling events, inviting
  people and answering invitations (the card says who is told, and how),
  changing and completing tasks, adding and changing contacts; writing a
  note page and adding to one; filling in a PDF form field by field (the
  form as it was kept as a version) and sending a PDF for signing at the
  places to sign found on it; writing a space page, wiki page or news post,
  editing a page's text (the changes shown line by line) and adding or
  changing list items, with your role on the space; moving a Deck card
  to another stack, assigning it, labelling it, setting its due date,
  commenting on it and archiving it (the card before and after); writing
  a Word document, an Excel workbook (from tables) or a PowerPoint
  presentation (a title slide, a slide per heading, long text shrunk a
  little or carried over to more slides so nothing runs off a slide,
  tables as tables, "Notes:" as speaker notes) into Files; saving an answer as a
  Markdown file or a PDF with its sources listed. Each shows what it will do, every
  recipient and the whole message included, with Confirm and Decline;
  only Confirm runs it, as you. A document's text is shown formatted,
  a few lines with Show all. Recipients not in your contacts are
  pointed out. A change confirmed after someone else changed the same
  thing is refused, not written over theirs.
- Open, a source or Show opened from the panel on a phone (or wherever
  the panel covers the app) tucks the panel away and shows the file; the
  Copilot button brings the chat back as it was. On a wide screen the
  file opens beside the panel.
- Presentations: "make a presentation about ..." (or "of this", or from
  files you name) gives a designed slide deck: the outline appears in the
  chat within seconds, then each slide in its place as it is written (a
  number of slides you name is the number made), in
  one of ten themes (a calm default in the organisation's colour). Every
  text is sized to fit its box in the fonts PowerPoint, Hearth Office and
  LibreOffice draw it in; slides cite the chat's numbered sources and end
  with a sources slide; speaker notes on every slide. Open a slide to see
  it full size with its notes. It stays with the chat until you press
  Save to Files (then Open in Office), or Download it. Every shape and
  text is an editable PowerPoint shape.
- Pictures on slides: your own pictures or a folder of them ("with the
  photos in Trip 2026"), figures (line charts, pies, flowcharts and the
  rest of the figure types) drawn in the deck's colours, and, when the
  admins chose an image model, pictures made for the slides that need
  one. The organisation's logo is on the title slide; the sources slide
  links to each source.
- Change it in the chat: "make slide 4 a timeline", "add a slide on
  costs after 3", "take out slide 6", "put a picture of a lighthouse on
  slide 2" or "make that picture warmer" change that slide alone; another
  theme from the card redraws it at once.
- Reports: "write a report on ..." gives a Word document made the same
  way: the sections appear in the chat as they are written, side by side.
  Numbered headings, lists, tables that fit the page with their header
  repeated, figures and pictures with numbered captions, citations as
  numbered references with the list on its own page, a title page with
  the organisation's logo and colour, page numbers. It stays with the
  chat until Save to Files (then Open in Office), or Download.
- Infographics: "make an infographic of ..." gives a designed poster: a
  title, key numbers, a few sections of short points (some with a
  figure) and a takeaway, in the organisation's colour or one of six
  named styles, landscape, portrait or square. Shown in the chat when it
  is drawn; Save to Files or Download as a PNG.
- Web search and reading: when an admin chooses a search tool (one set up
  in LiteLLM), the Copilot searches the web and reads pages and PDFs, each
  cited with its link. Pages are fetched from the open internet only,
  never from the server's own network, without cookies. A page you name is
  read even with web search off. A page at an address you did not write
  and no search listed is read only after a Confirm that shows the whole
  address, so text in a mail or file cannot have your data sent
  somewhere.
- Literature: PubMed (with your own NCBI key from References, if you set
  one), open full texts from PMC, arXiv, preprint servers (medRxiv,
  bioRxiv and others through Europe PMC), a paper by DOI, PMID, PMCID or
  arXiv number, each cited with its link; papers can be saved to your
  References after a Confirm, into a collection if you name one. It
  lists, searches within and makes References collections and puts
  references in or out of them, asking which one when a name fits
  several.
- Pictures: with a model that sees pictures, the Copilot looks at a
  picture in your files when you ask about it. It edits pictures (crop,
  resize, rotate, flip, adjust light and colour, redact boxes, convert to
  JPEG, PNG, WebP or AVIF) and writes SVG drawings, each after a Confirm,
  saved as a copy or as a new version (the old one kept). SVGs are
  cleaned of scripts, links and outside references, and shown as
  pictures.
- Figures: charts (pies, histograms, heat maps), plots, flowcharts,
  timelines, Gantt charts, sequence diagrams, tables, concept maps and
  more, drawn in the chat for light and dark pages and saved as a new SVG
  in the Copilot folder; a PNG, a dark version or a copy in another
  folder after a Confirm.
- Workbooks: Excel workbooks the Copilot builds, with several sheets and
  formulas worked out when opened, saved in the Copilot folder.
- Charts from your data: a bar, line, area or scatter chart from a CSV or
  TSV file or a sheet of an .xlsx or .ods workbook, its numbers read from the file (rows with the same category
  summed, averaged or counted; the largest few), never retyped.
- Interactive pages: quizzes, flashcards, calculators, simulations and
  games written as HTML and shown working in the chat, and saved as an
  HTML file in the Copilot folder (or the folder named); changed in the
  chat (each change saved over that file, the earlier page kept as a
  version and in the chat), shown in Files, opened alone or downloaded. A page runs sandboxed: an origin of its own, no network,
  no storage, no reach into Hearth or your account.
- Image model: when an admin chooses one, the Copilot makes pictures from
  a description and changes pictures (yours or ones it made); they are
  shown in the chat and saved to Files only after a Confirm.
- Any picture in a chat (a figure, a made picture, an attached picture, a
  drawing) opens on a press in a viewer: fitted or full size, Download
  under its name, Open in new tab, Save to Files (at the top of your
  files) for a picture of your own chat, Close or Escape.
- Tools for sending and changing things are loaded only when a chat needs
  them, so a plain question is answered as fast as before.
- Save as under any answer saves it, with its sources, as Markdown, PDF,
  Word, PowerPoint or Excel at the top of your files.
- It searches inside your files and notes by words and meaning
  ("Search inside files and notes"), beside finding files by name.
- In the panel, "this folder" means the folder you have open.
- Instructions for every chat and a memory between chats (asked to
  remember or forget; shown, edited and switched off in Settings,
  Copilot). After the Copilot has read a file, a message or a page in
  the same turn, a change to the memory is shown for a Confirm first.
- Projects: a chat folder with instructions and files that every chat in
  it (and in folders inside it) is given; New chat in a folder's menu.
- A question written while an answer is written waits its turn and is
  sent when the answer ends (taken back from its chip).
- Chats are kept, renamed, pinned, put in folders, archived and deleted
  (with Undo) from the history. A chat can be shared by link: anyone signed in to Hearth with the link reads it, and
  no one but you can continue it.
- Editing a question and sending it again, or asking for another answer
  (with another model if you like), keeps the earlier one: a chat is a
  tree of versions and answers, and any of them can be shown again.
- Any chat model LiteLLM offers can answer any one question; the list
  says which models see pictures.
- History: folders (nested), pinned and archived chats, and search over
  your own questions and answers, newest first, a page at a time.
- Attachments: pictures and documents from Files (read where they are)
  or uploaded from the device (kept in your "Copilot uploads" folder).
  Pictures go to models that see them; documents are read whole, up to
  about 150 000 words and what the chosen model can read. Attachments are
  cited like any other source.
- Answers stream as they are written, with the steps taken (searching
  files, reading a message) shown as they run; Stop ends an answer, from
  any tab or device, and keeps what was written. Each answer records its
  model, its time to the first word, its tokens and, where LiteLLM names
  a price, its cost.
- A long chat opens at its newest turns at once; older ones come in as
  you scroll up, without the page moving.
- Answers are drawn as Markdown: code blocks with their language and a
  copy button, tables that scroll inside their own box, and maths written
  in TeX ($...$, $$...$$) drawn as formulas.
- Each question has Copy and Edit; each answer Copy, Answer again, Answer
  with another model and Branch from here (the next question follows
  that answer). Arrows under a question or an answer move between its
  versions. Each answer names its model; its time to the first word is
  shown on hover.
- The composer takes several lines, files by its button, pasted or
  dropped anywhere on the chat (pictures shown as previews), and the
  model for that question: LiteLLM's chat models, the ones used lately
  first, those that see pictures marked. A picture for a model that does
  not see pictures is said before sending. Offline, the composer says so
  and waits. On a phone Enter is a new line and the Send button sends.
- Keyboard: Enter sends, Shift+Enter is a new line, Esc stops the answer,
  ↑ in an empty field edits the last question, Shift+Esc goes to the
  field, Alt+N a new chat, Alt+R answers again, Alt+C copies the last
  answer, ? lists them.
- On a phone the history is a sheet over the chat, the composer stays
  above the keyboard, and the panel covers the app with a list of chats
  of its own.
- Settings, Copilot: your chat model, Make pictures (off by default: the
  Copilot draws diagrams and charts as SVG figures, which are more
  accurate) and the image model it uses when on, each the default or one
  the admins allow; the composer's model menu turns pictures on or off
  for one chat. Web search on or off, Show steps (collapsed to one line,
  the default; expanded; or hidden, the answer alone, with the steps
  under the answer's ⋯ menu), the voice answers are
  read aloud in (your Reader voice, or any voice the Reader offers), and
  whether the Copilot may use your mail, files, calendar (with contacts
  and tasks) and notes, each on until you switch it off. Each choice
  applies from the next question. Read aloud under an answer plays it
  in that voice.
- Administration, Copilot: the Copilot on or off, the assistant in the
  Office editor on or off, the default model, which the Office editor's
  assistant uses too (one setting for both), and the chat and image
  models people may choose besides the defaults. The models offered are
  those LiteLLM lists for chat; a choice the admins later take off the
  list is the default again.
- Administration, Copilot, Web search: the LiteLLM search tool the
  Copilot searches with (Off by default; LiteLLM's search tools are
  listed).
- Administration, Copilot, Image model: the LiteLLM image model the
  Copilot makes and changes pictures with (Off by default; the models
  LiteLLM lists as image generation are offered). The daily limits below
  apply to its tools like any other.
- Administration, Copilot also holds this server's limits: how many questions a day each person may ask, and how many
  times a day each may use each of the Copilot's tools. None are set
  unless an admin sets them.
- Guests have no Copilot.

Every model call goes through LiteLLM; the key stays on the server. The
Copilot needs LITELLM_URL and LITELLM_KEY_FILE; without them it is not
offered.

## Office

Documents, spreadsheets and presentations (.docx, .xlsx, .pptx, the
OpenDocument formats and the older Office formats) open in Hearth
Office, Hearth's fork of Euro-Office, full screen under Hearth's header, with a slim bar for the way
back, the versions and sharing.

![Two people editing one document in Hearth Office](docs/screenshots/office-coediting.png)

- The engine reaches Hearth through its WOPI host (internal/office).
  Every request it makes is checked in one place: a short-lived access token for
  one person and one file (signed, and revocable: it lapses an hour after
  its last use and never lasts more than ten hours), the engine's network
  address against the allow list, its proof-key signature, and the
  person's access to the file as it is at that moment. Removing a share,
  a link or an account stops an open editor at its next request.
- Saving is an ordinary write: the quota, the virus scan, the activity
  feed and the sync clients see it, and the content it replaces becomes a
  version. Hearth Office saves on every Save as well as when the last
  editor leaves.
- Converted ahead: when a document, spreadsheet or presentation is
  uploaded or changed, a background job asks Hearth Office to convert it
  for the editor then, so its next open does not wait for the
  conversion. A file someone has open is left until they finish.
  Converted copies are kept across engine updates (two Docker volumes).
- An editor kept ready: on a computer, while Files lists office
  documents, the editor is loaded in the background for the file type
  listed most; opening such a file to edit shows it in that editor without
  waiting for the editor to load (about a second sooner). It follows the
  admins' "Prepare the editor in the background" switch, and is not used
  on phones or on a costly connection.
- Fewer round trips: an open in the editor kept ready gets the engine's
  editor page with Hearth's own answer (Hearth's server asks the engine
  for it), the converted document arrives with the editor's first
  message instead of a download of its own, and an editor's address
  tells the browser to connect to the engine before the page is read.
- While a document is open, the engine's lock is also a file lock:
  WebDAV and the sync clients get "locked" rather than overwriting it.
- Co-editing: everyone with write access edits at once.
- Phones: documents, spreadsheets and presentations open in the engine's
  phone editor, full screen under a slim bar with the way back. A
  document opens in its reader first and the pencil starts editing;
  spreadsheets and presentations open editing. Formatting is in the
  editor's top bar (the A with a pencil). The editor ends above the
  on-screen keyboard and keeps clear of the notch and the home bar.
- Shares: a read-only share opens read only; a public link opens read
  only or editable as the link allows, and its visitor gives a name once.
- Repair a copy: a damaged document, spreadsheet or presentation (cut
  short, its zip index lost, broken XML, missing pictures, styles or
  bookkeeping parts) gets a repaired copy beside it, "name
  (repaired).docx", from the file's menu in Files (and from the editor
  when the engine reports that a file does not open). The original is not changed; the copy lists
  what it could not keep ("1 picture missing"). Word, Excel, PowerPoint
  and OpenDocument files; done by Hearth itself, in milliseconds for a
  typical file.
- New: Files' New menu makes a document,
  spreadsheet or presentation (blank in the admins' format, OOXML or ODF,
  or from a shared template), then open it.
![Administration, Office](docs/screenshots/office-admin.png)

- Administration, Office: Office on or off, Hearth Office's addresses,
  Hearth's address
  for the engine, the allow list, who may use Office (groups), which file
  types open, the format of new documents, shared templates, extra fonts,
  secure view (a watermark, no download, print or copying out: for all
  documents, read-only ones, shared ones, public links, links that hide
  downloads, groups or tags), and whether the editor is prepared in the
  background (on by default: when Files lists office documents, the
  engine's service worker fetches the editor while the page is idle, so
  a first open is as fast as a later one; never on data saver, 2G or 3G,
  mobile data, or a phone that does not say what its connection is).
  The editor's assistant is switched on, and its model chosen, in
  Administration, Copilot, with the Copilot's.
- Settings, Office: the editor's interface (tabbed or compact) and theme
  (as Hearth, light or dark), and a Zotero key for the editor's Zotero
  add-in (kept sealed, handed to the person's own editor only).
- The editor wears Hearth's colours: Hearth writes the engine's colour
  themes from theming into the folder it shares with the engine.
- AI Tools in Hearth Office, a tab in all three editors: a chat beside
  the document (a Copilot chat with the document's text as it is now, and
  the Copilot's search, PubMed and References), and quick actions:
  summarise, rewrite, simplify, expand, proofread, translate, suggest a
  title, key points, contents, draft, explain a formula, notes to slides.
  A model picker lists the chat models LiteLLM offers and starts on the
  person's own model. Every answer is shown first and goes into the
  document only when accepted, in a text document as a tracked change.
  Off by default (Administration, Copilot, the Office assistant switch);
  for signed-in people only. Requests go from the editor to Hearth's page
  to Hearth's API with the person's session, then to LiteLLM, whose key
  never leaves the server.
- Thesaurus (Review tab and the right-click menu): synonyms from the
  OpenOffice and LibreOffice thesauruses kept in the engine's image,
  offline; English, other languages as data packs.
- Spelling and grammar (Review tab): checked by Hearth's own LanguageTool
  server (LANGUAGETOOL_URL), on a network with no way out; the editor
  reaches it only through Hearth, and nothing is kept.
- Speech input (Home tab): Dictate in the editor, recorded and recognised
  on Hearth's page with the person's Dictate settings; the words go in at
  the cursor. Closing its panel (the ✕, or Escape in it) stops at once:
  the microphone is let go and words still being recognised are dropped.
  Every add-in panel closes the same way.
- Photo Editor (Plugins tab): crop, rotate and adjust a picture in the
  document, in the browser. Citations and Zotero are under References
  below.
- The admins' extra fonts: Hearth Office picks them up from the shared
  folder when it restarts.
- Microsoft's core fonts for the web (Times New Roman, Arial, Georgia,
  Verdana, Courier New, Trebuchet MS, Comic Sans MS, Impact, Webdings,
  Andale Mono, Arial Black) in Hearth Office, in the editor and in
  Convert to PDF. Their licence does not allow passing them on, so they
  are not in the engine's image: the deploy fetches Microsoft's own
  archives, checks them against pinned checksums and mounts the fonts
  into the engine (deploy/docker-compose.yml, ops-ansible's office part).
  Calibri and Cambria documents use Carlito and Caladea, which have the
  same widths and are in the image.
- Cascadia Code and Cascadia Mono, Microsoft's open coding fonts, in
  every weight, in Hearth Office and Convert to PDF, fetched by the
  deploy beside the core fonts.

Secure view in Hearth Office draws the watermark from the open request,
which the visitor's browser carries: it deters, but a technical visitor
could remove it. Print, download and copying out are refused by the
engine from what Hearth tells it directly.

## Signing

Signing PDFs, oneself or by others. It
is the signing for Office users too. It is part of the PDF app: a section of its navigation (To sign,
Sent, Request signatures, Sign a PDF, My signatures, Certificates,
Verify).

- Your signatures: drawn with a finger, pen or mouse, typed in one of
  three script faces, or a photo of your signature with the paper taken
  out. Several can be kept; one signature and one set of initials are the
  defaults.
- Needs my signature: a view in Files listing the requests waiting for
  you and your own PDFs with an empty signature field or a place to sign;
  PDFs in Files' lists carry a small Sign or Fill mark.
- Requests start with their fields placed where the document has places
  to sign, date, initial or name, and at its own empty signature fields:
  given to the signers when the layout names as many parties ("Tenant",
  "Landlord") or signature blocks as there are signers, a table of
  signatures (an author list) one row to each signer in order, otherwise
  unassigned. Each field shows its signer's name in their colour; a
  click gives it to a signer from a menu. Fields can be placed by hand,
  moved (never over another), resized or removed. Send waits until every
  signer has a signature field and says who still needs one.
- A request in progress is kept as a draft as it is made: listed in Sent
  as Draft with the document's name and date, reopened as it was left,
  sent later or deleted. A draft sends nothing and gives nobody access.
- Dynamic XFA forms are not signed: signing would blank their pages for
  most viewers.
- Sign a PDF yourself: click where the signature goes and sign, either as
  a picture only or as a certificate signature (PAdES) with your picture
  in it. The signed file replaces the original, which stays as a version,
  or is saved beside it.
- Show name and date on the signature: on by default, a certificate
  signature's box shows "Digitally signed by" with the name and the date
  beside the picture; off, the picture alone. The certificate, signing
  time and timestamp stay in the signature either way, so a PDF reader's
  signature panel still shows them. Offered when signing yourself and
  when signing a request; the last choice is remembered.
- A click inside one of the document's own empty signature fields signs
  in that field, with a certificate or as a picture: an update appended
  to the file, so a form that allows only filling and signing can be
  signed, its security settings and earlier signatures untouched. A
  field already signed (with a certificate, or with a picture, which
  makes the field read-only), or locked by an earlier signature, is
  refused.
- A certificate signature, and the name, initials and text fields a
  signer fills, show their words in their own script: Yoruba with its
  dots and tones, Arabic and Hebrew (right to left), Devanagari, Chinese,
  Japanese, Korean and emoji, in embedded subset fonts, so the text can be
  copied and searched.
- Certificates: your own (a .p12 or .pfx file, kept with your Office
  settings so both use the same one), or one from Hearth's own signing
  authority. Hearth's are trusted only where its authority certificate is
  installed; Certificates offers it for download, and it is published at
  /api/v1/signing/ca.crt with its revocation list at /api/v1/signing/ca.crl.
- Timestamps and long-term validation: with PDF_TSA_URL set, every
  signature gets a timestamp from that authority, and the file carries
  the certificates and revocation evidence needed to verify it years
  later (PAdES B-LT). Completed requests also get an archive timestamp
  (B-LTA), renewed by a daily job a year before the timestamp's
  certificate or its algorithms (ETSI TS 119 312) reach their end.
- Requests: send a PDF to Hearth people and anyone with an email address,
  one after another or all at once, with a message, a closing date and
  reminders. Place each signer's fields on the pages: signature,
  initials, date, name, text. Each signer gets a private link by mail
  (the owner can also copy it). Each signature is made with a certificate
  issued for that signer, so the file says who signed, and later
  signatures never break earlier ones.
- Signing mails: the request, reminders, completed, declined, cancelled
  and expired notices to signers, and completed, declined and on-paper
  notices to the sender, in one template in the server's colours: who
  asks, the document, the sender's message, the date to sign by, one
  button, a plain-text part, and a dark palette for mail programs that
  use one. Admins change each mail's subject and heading with fixed
  placeholders and see a preview (Administration, Signing).
- Identity checks, chosen per signer: the link alone, a six-digit code
  sent by email (10 minutes, once; this browser then counts as the
  signer's), or signing in to Hearth as that account (how it signed in is
  recorded). Until the check is passed, the link shows nothing of the
  document.
- Agreeing to sign electronically: before signing, the signer reads the
  disclosure the admin sets and agrees, declines (the sender is told) or
  asks to sign on paper (the sender is told; the request stays open).
- Signing: draw, type or upload a signature, see it in place on the
  document, then press Sign. Works on a phone: one column, the Sign
  button in a bar at the bottom.
- The trail: every step (sent, opened, code sent, identity confirmed,
  agreed, document opened, signed, declined, completed, sealed, copies
  sent) with its time, network address, browser and the document's
  SHA-256 before and after. Each event's hash covers the one before it,
  so any later change shows; the request's page checks the chain.
- The signing certificate: when everyone has signed, a PDF naming every
  signer, how they were identified and when they agreed and signed,
  with every event, and the whole trail attached as audit-trail.json. It
  is sealed by Hearth's seal certificate and timestamped. The signed PDF
  and the certificate are saved next to the original, saved for signers
  with Hearth accounts, and mailed to every signer and the sender
  (attached up to 7 MB, else as a link); each signer's link downloads
  both. A declined or cancelled request gets a sealed record too. The
  certificate is a PDF/A-3 document set by Typst on A4: names in any
  script (Arabic, Hebrew, Devanagari, Chinese, Japanese, Korean, emoji)
  as typed, the trail as a table, every hash in monospace.
- If anything after the last signature fails (an engine or the
  timestamp authority down), the signatures stay made and a job
  finishes the record and copies when it can; admins are told when it
  gives up, and can retry it in Administration, Jobs.
- How it was produced: a technical statement of how a request's records
  were made, for whoever has to certify them as evidence (for example
  under section 84 of Nigeria's Evidence Act). It is not that
  certificate. Also PDF/A-3, set by Typst.
- Retention (Administration, Signing): how long Hearth keeps completed
  requests (10 years by default), declined, cancelled or expired ones (1
  year), and identity evidence such as codes sent (90 days); a legal
  hold on a request keeps it regardless. Files in people's folders are
  never removed by this.
- A remote signing service: the address and client credentials of a
  qualified trust service provider's Cloud Signature Consortium API, and
  a check that lists its credentials and whether each is qualified. It
  is not offered for signing: that needs a paid trust service, and
  nothing more is built for it.
- What it reaches: docs/signing-legal.md says, per jurisdiction (US, EU,
  Nigeria), which requirements are met and which are not, with the
  results of the EU's DSS validator and pyHanko on Hearth's documents. It
  is a technical description, not legal advice.
- Verify: every signature in a PDF, checked (unchanged since signing, who
  signed with what certificate, when, the PAdES level, changes made
  afterwards, validation data), and a signing certificate's attached
  trail with its hash chain, from Signing or a PDF's Signatures tab in
  Files.

## Notes

Notebooks, sections and pages, as OneNote has them, in the Notes app.

- Select a section's pages to move, take out or delete them together.
- A page holds typed text (headings, bold, italic, underline, strike,
  highlight, lists, to-do lists, quotes, code, tables, links), pictures
  and files pasted or dropped in, stylus ink and sketches.
- Pasting keeps what was copied: a table from a chat answer, a
  spreadsheet or a web page arrives as a table, with the line breaks and
  bold in its cells; Markdown text becomes headings, lists, to-dos,
  quotes, code, links and tables; rows of cells with tabs between them
  become a table, and lines behind bullet signs a list. Ordinary text is
  pasted as typed, and so is anything with Paste as plain text
  (Ctrl+Shift+V) or inside a code block.
- A table with many columns scrolls sideways in its own box, on a phone
  too, instead of squeezing its columns.
- While the cursor is in a table, a bar of buttons adds rows above or
  below and columns left or right, aligns a column left, centre or
  right, and deletes a row, a column or the table; each press is one
  step of Undo, and the file keeps a standard Markdown table, its
  columns' alignment included.
- Ink is drawn on the page: a pen draws at any time, with its pressure
  (its eraser end erases); a mouse or one finger draws once Draw is on,
  and two fingers scroll and zoom. A hand resting on the screen while
  the pen writes leaves no mark, and Pen only leaves drawing to the pen.
  Strokes are smoothed and taper at their ends; a finger's or mouse's
  line is thinner when drawn fast, a pen's follows its pressure. Drawn
  at the screen's rate on long pages, and sharp at any zoom.
- Ink tools in one row: pen and highlighter (five colours and three
  widths each, under the colour button), an eraser for whole strokes or
  only the part under it, a lasso to select, move and delete strokes,
  undo and redo. Drawings are kept as vector
  strokes with their points and pressure. A drawing keeps its size
  beside the text at any window width, and is scaled down only where it
  does not fit.
- Full width, in the page's menu, lets the page fill a wide window
  instead of a sheet of readable width.
- Sketches open in Excalidraw over the page and are kept as a picture
  with the drawing inside it.
- A page can be filed in more sections than its own (Also file in); a
  link to another page (Link to a page) shows on that page under "Linked
  from".
- Live co-editing: everyone with the page open sees the others' typing
  at once, and who else is there.
- Dictate in the editor's toolbar.
- Search from the header's search box; Home's Notes section shows
  the pages changed last; Notes' own New page starts one.
- Sharing a notebook is sharing its folder: the notebook appears in the
  other person's Notes, read only or editable as shared.
- A public link to a notebook or a section is view only. Its page shows
  the sections and pages with the open page beside them (on a phone the
  list, then the page). Someone signed in who has the notebook shared
  with them opens the link in their own Notes, with their own rights.
- The chevron beside a notebook folds its sections away; this browser
  remembers it for each person, and the notebook you are in stays open.
- The web clipper: Settings, Notes has a "Clip to Hearth" bookmark to
  drag to the bookmarks bar. On any page it clips the selection, or the
  page's main text when nothing is selected, with its pictures, into the
  section picked.
- Import (Notes, Import notes): Joplin (.jex), Evernote (.enex), OneNote,
  Markdown notes in a .zip (Joplin's and Obsidian's Markdown exports
  too), or a notes folder already in Files. Each
  import makes new notebooks; links between imported notes stay links.
  The upload shows its progress, and the dialog ends on what was imported
  and what could not be.
- OneNote: a whole notebook (.onepkg, from File, Export, Notebook in
  OneNote for Windows), a notebook folder downloaded from OneDrive (.zip),
  a single section (.one, from OneNote 2016 and later or OneDrive), or a
  page saved as Single File Web Page (.mht). Sections keep their order and
  colours (a section in a section group is named "Group - Section");
  pages keep their order and creation date; text keeps its formatting,
  headings, nested lists, to-do boxes, tags (as a sign or the tag's name
  before the text), tables and links, and links between pages of the
  notebook lead to the imported pages. Pictures and attached files come
  along; pen drawings become Notes ink, so the pen goes on drawing on
  them. A subpage follows its page, its level kept in the page's front
  matter (onenote-level). Password-protected sections cannot be read
  (remove the password in OneNote first); OneNote's math is kept as text,
  audio and video recordings as attached files.

Every page is a Markdown file in its owner's Files, at
/Notebooks/<notebook>/<section>/<page>.md, with its pictures, ink
(.ink.svg) and sketches (.excalidraw.png) in the notebook's _resources
folder, so the desktop and phone sync apps sync them and any
Markdown editor opens them. A page changed in a sync client or in Files
shows the change the next time it is opened. Versions, trash, quotas and
sharing are Files' own. Notes are not end-to-end encrypted, so search
(and later the assistant) can read them with the person's permissions.

- The file format is Obsidian-compatible Markdown, specified in
  docs/notes-syntax (with the test cases every reader passes): links
  between pages by name (`[[Page]]`, `[[Section/Page|text]]`, to a
  heading or a block), tags, callouts, block ids, embeds, footnotes,
  math and comments. A page's order, the other sections it is filed in
  (front matter `order` and `also-in`), and colours and order of
  notebooks and sections (`_notebook.json` in each notebook) are in the
  files too: a restore of the files alone loses nothing.
- Saving keeps the file as it was wherever the page was not edited: a
  page opened and closed is never written, an edit to one paragraph or
  list item changes only its lines, and what Notes does not show as
  formatting (other tools' syntax, raw HTML, footnotes, comments, odd
  spacing, line endings) is shown as its Markdown source and kept byte
  for byte.
- Subpages live in a folder named as their page, beside it (Asthma.md
  and Asthma/), and are listed under their page.
- The index Notes keeps beside the files (lists, links, tags, search) is
  rebuilt from the files alone with `hearth notes reindex`.
- Notebooks made before this format are moved to it by `hearth notes
  migrate` (see Commands): a dry run first, every change kept as a
  version and undoable.

## Markdown files

.md and .markdown files open formatted from Files, as GitHub shows them.

- Headings, lists, task lists, tables, code, quotes, links, pictures,
  footnotes and a safe part of HTML (details, kbd, sub, sup, centred
  paragraphs and pictures).
- Pictures beside the file ("img/photo.png", "../logo.png") are loaded
  from Files with the reader's own permissions. Pictures from other sites
  are not loaded: a link to each stands in, so opening a file never tells
  another server who read it.
- Edit shows the file's text with a live preview beside it (on a phone,
  Write and Preview tabs); Save or Ctrl+S keeps the old content as a
  version. If someone changed the file meanwhile, nothing is overwritten:
  keep both (yours is saved beside it), replace, or discard yours.
- The file is saved exactly as it was except where it was edited (its
  line endings and byte-order mark included). Files that are not UTF-8
  are shown, not edited.
- Read-only shares and public links show the file formatted, without
  Edit.
- Scripts, styles, frames and forms in a file are never run or shown;
  links can only go to the web, to mail, or to other files.
- Files up to 2 MB open in the browser; a 1 MB file is drawn in parts
  without holding up the page.
- Export PDF (when Typst is set up, below) sets the file on a clean A4
  page and saves the PDF beside it or downloads it; pictures beside the
  file come along, pictures from other sites stay out.

## Text files

Plain text files open as text from Files: what Files types as text or
source code (.txt, .log, .json, .yaml, .xml, .go, .py and the like) and
.csv files.

- Edit shows the text in a plain monospace editor; Wrap lines turns
  wrapping on or off (remembered per browser). Save or Ctrl+S keeps the
  old content as a version; a change made meanwhile is never
  overwritten: keep both, replace, or discard yours, as for Markdown.
- The file is saved with its own line endings and byte-order mark.
  Files that are not UTF-8, or over 5 MB, are shown read-only with a
  note; files up to 10 MB open in the browser.
- Read-only shares show the text without Edit; a locked file's save is
  refused with the reason.

## Typst documents

.typ files are Typst documents: written as text, set as pages.

- A .typ file opens as its pages, compiled in the browser, and zooms
  (buttons, Ctrl+wheel, two-finger pinch).
- Edit shows the source in a code editor with Typst highlighting beside
  the live preview (on a phone, Write and Preview tabs). Typing never
  waits for the preview. Errors are underlined at their place and listed
  below the source; a click jumps to the line.
- The editor completes typst's functions and their parameters, labels
  and citation keys after @, and file names in paths; pointing at a name
  explains it. A click in the pages selects its source, and the line the
  caret is on is outlined on its page. Outline lists the headings, Fonts
  the fonts to use, and Add a file puts a picture or any file into the
  document's folder (a picture is placed with #image).
- Several people edit one document at once, each seeing the others'
  carets and selections with their names. There is no Save: Hearth
  writes the file a moment after typing stops (each write a version in
  Files), and the bar says Saved, Saving or Offline. Edits made offline
  are sent when the connection is back and merge with everyone else's;
  a change made to the file outside the editor meanwhile is merged too.
- The whole Typst language, as in typst's documentation: every example
  of the tutorial, the guides and the reference compiles in Hearth
  (scripts/test-typst-docs.sh checks all 725 against typst itself).
- Any file in the document's folder and the folders under it can be
  used: pictures, .bib and other bibliography files, data (CSV, JSON,
  YAML, TOML, XML), other .typ files (#include), plugins (.wasm), syntax
  and theme files for code blocks, and any text read with read(). Files
  are read with the reader's own permissions; hidden files and anything
  outside the folder are never read.
- Export compiles the document on the server with the same Typst
  version and the same fonts as the preview: a PDF saved beside it (a new
  version when it is there) or downloaded, PNG or SVG pictures of the
  pages (a .zip when there are several), or HTML. These are the formats
  typst makes itself; its HTML export is experimental in typst 0.14 and
  leaves out equations.
- New, Typst document (Files' New menu)
  starts blank or from a letter, a report or a CV.
- Packages from Typst Universe (`#import "@preview/cetz:0.4.2"`) work in
  the preview and the export, from Hearth's own mirror: the server
  fetches a version (and the packages it imports) the first time a
  document uses it, keeps its checksum and never replaces it; the
  compiler itself never reaches the network, and the browser gets
  packages from Hearth only. Administration, Typst packages lists what
  is mirrored, fetches the package list again (it is fetched daily too)
  and removes a version.
- Cite in the editor: the first time, pick a References library or a
  collection and a style (typst's own: AMA, Vancouver, APA, IEEE and
  the rest; or one of Hearth's CSL styles, copied into the folder);
  Hearth writes the library as references.bib beside the document and
  adds the #bibliography line. Then Cite searches the library and
  PubMed in one box and inserts @key; a paper from PubMed is added to
  the library first. The file is brought up to date when the document
  is opened, cited in or exported, and written only when the library
  changed. Keys are the same as in References' BibTeX export.
- Fonts are a bundled set only, so a page
  looks the same everywhere: typst's own (Libertinus Serif, New Computer
  Modern and its Math, DejaVu Sans Mono), Inter, the fonts typst's
  documentation uses (IBM Plex Sans and Serif, Inria Serif, PT Sans,
  Roboto, Source Serif 4, Ubuntu, Cascadia Code, Fira Math, STIX Two
  Math, XITS Math, Noto Sans Math and Symbols 2), Noto Color Emoji, and
  for other scripts IBM Plex Sans Arabic and Noto Sans Arabic, Hebrew,
  Devanagari and CJK SC. The browser fetches a font only when a
  document uses it. Fonts of your own (.ttf, .otf, .ttc) placed in the
  document's folder or in a fonts folder in it are used too, in the
  preview and the export, and fonts an admin adds for everyone
  (Administration, Typst packages); the machine's own fonts never are.
- Public links show the pages read-only; the visitor's browser compiles
  them and the server only serves the files.
- Every export runs confined: its own folder holding only the files the
  document uses, no network, no other files on the machine, and limits on
  time, memory, input and output size and on how many run at once (the
  TYPST_ settings). A refusal says which limit.
- The preview stops a compile that runs past 20 seconds or needs more
  than 1.5 GB, and says so.

## Pictures and SVG

Pictures are part of Files (no app of their own).

- A viewer for every picture: JPEG, PNG, GIF (animated), WebP, AVIF,
  HEIC and HEIF, TIFF, BMP and SVG. Fitted to the window, wheel and
  pinch zoom, pan, double tap to zoom, swipe or arrow keys through the
  folder's pictures, swipe down to close, turn for viewing.
- Large pictures open quickly: a 2048-pixel copy first, the full picture
  only when zoomed past it. Pictures a browser cannot draw (HEIC, TIFF)
  are shown from the server's copies. Upright from their EXIF
  orientation.
- A Picture tab in a file's details: dimensions, format, colour profile,
  camera, lens, exposure, when and where it was taken (with a map link),
  and buttons that remove the place or every detail as a new version
  without touching the pixels.
- An editor: crop with ratios (free, original, square, 4:3, 3:2, 16:9 and
  the upright forms), turn, straighten, flip; exposure, contrast,
  highlights, shadows, saturation, warmth and sharpness, with a live
  preview; eight filters; arrows, boxes, text and pen; redaction that
  replaces the pixels (and drops every detail of the file); a text or
  picture watermark; resize; JPEG, PNG, WebP or AVIF out with a quality
  setting and the resulting size shown; keep all details, all but the
  place, or none; undo, redo and compare with the original.
- Every save is a new version of the file (the one before stays in
  Versions) or a copy; the edit is applied on the server to the full
  picture, so nothing is lost to the preview's size.
- On phones the editor keeps to crop, turn, straighten, light and colour,
  filters and saving.
- Batch actions on a selection (one picture or hundreds): resize,
  compress, convert, turn, watermark and remove details, as copies or
  replacing each picture (the one before stays in Versions), with
  progress per picture and the first picture's resulting size and
  dimensions shown while the settings change. Animated pictures are left
  as they are.
- Resize by the longest side, by width and height (fit inside, fit and
  pad, fill and crop with the part to keep, or stretch) or by percent; presets Web
  1920, Email 1280 and Thumbnail 400; never enlarge; light sharpening
  after shrinking; Lanczos scaling; upright from the EXIF orientation.
  Large JPEGs and HEICs are decoded already shrunk when made much
  smaller, which makes them several times quicker.
- Frame: pad a picture out to a ratio (1:1, 4:5, 3:2, 4:3, 16:9, 9:16)
  without scaling it, and a border of even width; fit and pad to an
  exact box; white, black, grey or transparent around it.
- Watermarks in batches with a text or a picture from Files, at one of
  nine places or repeated across, with its size and opacity.
- Compress by quality or to a largest file size (the quality is lowered
  first, then the picture made smaller if needed); any format in
  (including HEIC), JPEG, PNG, WebP or AVIF out; colours kept with their
  profile or converted to sRGB (AVIF always is, being written without a
  profile); details kept, kept without the place, or removed.
- SVG: drawn safely everywhere. Scripts, event handlers, foreignObject,
  animations and anything fetched from elsewhere are removed before
  Hearth draws an SVG (thumbnails, previews, Theming's logos). A code
  view with a live preview beside it (two tabs on a phone), saved as a
  new version; Clean saves the sanitised form; Export saves a PNG at a
  chosen width.
- The picture engine (imageops/, Rust) runs as a separate, confined
  process per job: only its job's folder, no network, no new programs,
  limits on memory, time and pixels.
- Not offered: background removal (see docs/decisions.md, "Pictures in
  Files").

## Passwords

A password manager in Hearth, built as a Bitwarden client in front of
Vaultwarden (the Bitwarden-compatible server), so the same vaults also
open in Bitwarden's own apps and browser extensions.

- Logins (user name, password, one-time codes, web addresses with their
  match setting), cards, identities and secure notes, with custom fields
  (text, hidden, yes or no), notes, favourites, folders (nested by name,
  "Bank/Cards") and attachments.
- One-time codes (TOTP) shown live with a countdown, from a key, an
  otpauth:// address or a Steam key.
- Copy buttons; the clipboard is cleared again after a time you choose.
  Passwords and hidden fields stay as dots until shown.
- The generator: passwords (length, character sets, minimum digits and
  special characters, no look-alikes) and passphrases from the EFF's word
  list, from the navigation or beside the password field.
- Each changed password goes into the item's history (the last five).
- Instant search over the open vault, and from the header's search box
  while the vault is unlocked.
- Trash: deleted items can be restored, or deleted for good.
- Sharing through organisations: make one, add Hearth people who have a
  vault (one by one or a whole team), give each a role and the
  collections they may use, to edit, to view, or to view without
  passwords.
- Unlock with Hearth's sign-in (on by default) or with the vault password
  only; the vault locks after the minutes without use you choose, on
  Lock, and when the tab closes or reloads.
- Two-factor, your choice (off by default): require a sign-in that used
  two-factor before Hearth's sign-in unlocks the vault, and turn on
  two-step login for Bitwarden's apps with an authenticator app, security
  keys and passkeys (up to five), or both, with one recovery code shown
  once, all in Passwords settings. A security key is added on the vault's
  own address, in a tab Passwords settings opens, because Bitwarden's apps
  use it there.
- Import from a passwords export (JSON without a password, or CSV) and
  from Bitwarden (JSON, password-protected JSON, JSON
  encrypted for the same account, CSV). Export to Bitwarden's JSON, with a
  password or not encrypted.
- Bitwarden's apps: Passwords settings shows the server address and your
  sign-in name; the password is your vault password, plus a code from
  your authenticator app or your security key when two-step login is on.

The vault is encrypted and decrypted in the browser only, with
Bitwarden's own scheme (Argon2id, AES-256 with HMAC, RSA for shared
keys). Hearth's server passes encrypted values between the browser and
Vaultwarden and never sees an item in the clear. "Unlock with Hearth's
sign-in" keeps the vault key sealed with Hearth's master key, so whoever
controls the server could open those vaults; turn it off to rely on the
vault password alone. docs/decisions.md ("Passwords") has the design and
threat model.

## Deck

Boards of cards in stacks, in the Deck app.

- Boards in the navigation: Upcoming cards, All boards, Archived boards,
  Shared with you, and deleted boards with Restore. New, edit (title and
  colour), duplicate, export, archive and delete (with Undo) from a
  board's menu.
- Stacks side by side: add, rename (double-click the title), move by
  dragging their heading, archive all their cards, delete with Undo.
- Cards: drag within and between stacks with a mouse, or with a finger
  after a short press; with the keyboard, Space picks a card (or a
  stack's heading) up, the arrows move it and Space drops it. Move card
  sends one to another board.
- A card's details open in the sidebar: labels (each board has its own,
  in colours), people, groups or teams assigned, a due date with Mark as
  done, a Markdown description whose "- [ ]" items are a checklist ticked
  in place (the tile shows "2/3"), attachments, comments and history.
- Attachments come from Files without a copy: Attach from Files puts the
  file itself on the card, and everyone on the board can open it; Upload
  stores a file in your Files under Deck/<board> first.
- Comments with @mentions; the person mentioned is told.
- A card's assignees are told when it falls due (to the minute); overdue
  dates show red.
- Archive and delete cards with Undo; a board's Deleted tab restores
  stacks and cards.
- Sharing: a board is shared with people, groups and teams, each with
  Can edit, Can share and Can manage. Changes anyone makes show on every
  open copy of the board at once.
- Search from the header's search box finds boards and cards; the
  Home's Cards section lists what is due; cards with a due date show in Calendar, in their
  board's colour.
- Import boards from a Deck JSON export (`occ deck:export`);
  Export writes a board in the same format.
- The Copilot can find and read your boards and cards, and add a card
  once you confirm.

Long stacks draw only the cards near the screen, so a board of a
thousand cards opens and scrolls as quickly as a small one.

## References

A reference library for writing papers, in the References app: Hearth's
own alternative to Zotero.

- Your own library, and a library for each of your teams, shared with
  the team: its owner and admins add, edit and delete; members add and
  edit; guests in the team read and cite.
- Collections as folders, as in Zotero: nested as deep as you like, a
  tree that folds, each with its own notes; Show items from
  subcollections; Unfiled for references in no collection; collections
  moved from their menu or by dragging, and references dragged onto a
  collection. Tags; Markdown notes on every reference.
- Search the library, the collection you are in, or collections you
  choose.
- Add papers by pasting PMIDs, PMCIDs and DOIs in bulk (looked up at
  PubMed and Crossref), by importing a file (RIS, BibTeX, BibLaTeX, CSL
  JSON, Zotero RDF, EndNote XML, Refer/EndNote .enw, PubMed XML,
  MEDLINE .nbib, Web of Science, Zotero or Scopus CSV, or a .zip of a
  Zotero export with its files), or by hand.
- Search PubMed from References, with years, publication types and free
  full text as filters; a search that finds little offers PubMed's own
  spelling ("Did you mean"); a result's abstract shows when you point at
  its title, or under it with Abstract; papers already in a library are
  marked, and one or many are added, to a library and a collection, with
  their full records (abstract, MeSH headings).
- Duplicates: the same DOI, PMID or ISBN (books), or the same title,
  year and first author, unless the two carry different DOIs or PMIDs;
  similar ones (a year apart, or one copy without authors) listed apart.
  For the whole library or one collection. Merge keeps the best of each
  field (the full author list, the full date, the abstract, the full
  journal title, every identifier), with a choice for each field that
  differs, and joins tags, collections, notes and files; the other copies
  go to the trash, and citations of them still find the kept reference.
  Not duplicates keeps two references apart for good.
- An import or paste never adds a paper twice and never drops one
  unseen: the result lists each paper already in the library and the
  reference it matched, and puts it into the collection you imported
  into; or the copies are imported to merge later.
- PDFs are linked from Files, not copied, and open in the PDF workspace;
  in a team's library a file shows only to the people Files lets see it.
- Search over titles, authors, journals, abstracts, tags, notes, DOIs
  and PMIDs, in the app and from the header's search box.
- Export a library, a collection or a selection as RIS, BibTeX,
  BibLaTeX, CSL JSON, EndNote XML or Zotero RDF.
- The trash keeps deleted references until it is emptied.
- In Hearth Office's document editor, a Citations tab: Insert citation
  searches your libraries and PubMed in one box (papers found in PubMed
  are added to your library as you cite them), with a page, prefix or
  suffix for each source; Edit citation; Bibliography; Refresh; Style
  for the whole document (Vancouver, AMA, APA and 30 more, among them
  NEJM, The Lancet, BMJ, JAMA, Nature, JACC, the ESC's and Elsevier's);
  Citation list, which lists the document's citation marks and finds
  each.
- Citations are saved in Zotero's own Word format, so a paper written in
  Hearth stays live for a co-author who uses Zotero in Word or
  LibreOffice, and a Zotero-made paper can be edited and refreshed in
  Hearth. In .odt documents citations are plain text.
- Formatting uses citeproc-js with the Citation Style Language's own
  styles and locales, the processor and styles Zotero uses.
- In the same editor, the Zotero tab (Zotero's own add-in, kept in Hearth
  Office) for people who keep a Zotero library: it signs in with the
  Zotero API key set in Settings, Office, and writes the same citations,
  so a document may mix both.
- Settings, References: your own NCBI API key, used for your PubMed
  lookups instead of the server's (checked with NCBI when saved, kept
  sealed, never shown again; Replace and Remove).

A library of 10,000 references opens, sorts and scrolls without delay:
the list draws only the rows in view.

## Timeline

Files has a Timeline view beside List and Grid: the pictures and videos
of the open folder and its subfolders, or of all of Files at the top,
newest first by the date each was taken. Photos are ordinary files, read
where they are and never copied or moved.

- A folder's timeline holds what you see in it, as Google Drive and
  iCloud do: folders shared with you and placed inside it, and spaces'
  libraries, with the same permissions as the list. External and network
  storage is left out until you include that mount (a check per mount in
  the timeline's menu); a mount that does not answer never holds the
  timeline up: what was read shows, with a quiet note.
- A picture's date taken and size are read from its headers when it is
  written (upload, WebDAV, the sync clients, a copy), so it shows at its
  date at once; nothing is decoded and uploads are not slowed (measured:
  docs/performance.md). The rest (hashes, camera, small pictures) is made
  in the background.

- By the date and time each photo was taken where it was taken (the
  camera's zone, or worked out from its GPS clock), in justified rows
  under day headings. Opens at once, scrolls a hundred thousand photos
  smoothly, with a scrubber of years and months down the side.
- Blurred placeholders (ThumbHash) draw before the pictures arrive;
  pictures come in two sizes made in the background, and at once for
  anything you are looking at.
- The viewer: swipe or use the arrow keys, pinch or double-click to zoom,
  drag to pan; the original loads when you zoom in. Videos play in place;
  Live Photos play while you press LIVE. Details: date and time with its
  zone, the file and its folder, size, camera, lens and exposure.
- Edit in the viewer: crop, turn, straighten, light and colour. Save asks
  Replace (the picture before is kept as a version, and Undo puts it
  back) or Save as copy (a new file beside it).
- Live Photos (a still and its video) and RAW files beside their JPEG
  show as one photo, and are deleted and restored together.
- Select photos as in every list (a whole day too; a range with Shift;
  press and hold on a phone): favourite, archive, hide, download, send to
  Immich, delete.
- Archive and Hide (in the viewer's More and the selection bar) are your
  own marks and never change the file; each has Undo. The timeline's menu
  has All, Archived and Hidden; Hidden opens only after you confirm it is
  you again (a passkey or your password), like the iPhone's locked Hidden
  album.
- Keeps up with Files as it changes: uploads, moves, renames, deletes,
  restores and new versions. A small hourly catch-up picks up pictures
  written straight onto the disk, once Files has seen them; nothing walks
  anyone's files at night. End-to-end encrypted folders are never read.
- Background work never loads the server: it pauses while the server is
  busy (80 % memory or 90 % processors by default) and runs faster at
  night; Administration, Jobs shows each lane and why it waits.
- No faces, places or other recognition.

The launcher's Photos entry, for people who used Photos before, and the
old Photos addresses open the Timeline view of all of Files.

## Immich

Connect your own Immich in Settings, Immich, with an API key you make in
Immich (Account settings, API keys). Nothing is mirrored or indexed:
every list is read from Immich when you open it, with your own key.

- From Immich in Talk's + menu, Mail's attachments, Notes' toolbar and a
  Spaces picture block: Photos month by month, Albums and Search (Immich's
  search by meaning). The chosen photos are added as if picked from the
  device. Pictures in Immich's locked folder, archive or hidden are never
  shown.
- Favourite and Delete on the photos chosen in the picker: Delete asks
  first and moves them to Immich's trash (restorable there for 30 days).
- Send to Immich on a picture or video in Files (and in the timeline's
  viewer and selection) uploads it as a new asset; Open in Immich opens
  it there, found by its checksum.
- Thumbnails come through Hearth, cached by the browser and on disk
  (IMMICH_CACHE_DIR), so scrolling back costs Immich nothing.
- The key needs user.read, asset.read, asset.view, asset.download and
  album.read; asset.upload for Send to Immich, asset.update for
  Favourite, asset.delete for Delete. It is kept encrypted, and the only
  changes it ever asks of Immich are a new asset, a favourite and a move
  to the trash (never a permanent delete).
- Administration, Immich sets the address offered to everyone (it may be
  the server's own Immich on a private network); `hearth immich default
  URL` sets it from the command line.
- Phone backup stays with Immich's own app.

## Administration, System

One page for how the server and Hearth are doing now and over the last
hour, refreshed every 10 seconds while it is open (and not at all while
it is closed or the tab is hidden):

- Server: the load over 1, 5 and 15 minutes with the processors, the
  share of processor time in use, memory and swap, and the file store's
  disk (local storage).
- Each Hearth process (web and jobs when they run apart): how long it
  has been up, its build and Go version, its processors and memory
  against its container's limits, the Go runtime's memory and
  goroutines, its network in and out, and for the process answering
  people the requests and 5xx errors in the last hour.
- Database: its size, connections against max_connections, statements
  averaging over 250 ms (pg_stat_statements), the search index's tables
  and Valkey's memory.
- Background work: the lanes with work waiting or running, linked to
  Jobs.
- Services: Office, the virus scanner, LiteLLM, Qdrant, Vaultwarden,
  LanguageTool, LiveKit and the mail server, each answering or not (only
  those set up), asked at most every 30 seconds.
- People: accounts active in the last 5 minutes, 24 hours and 7 days;
  accounts, files and storage, shares and links.

Small lines show the last hour, a point a minute. Each process samples
itself every 10 seconds (its cgroup, /proc, the Go runtime and its own
request counters) into Valkey; nothing runs a shell command and nothing
is added to a request. GRAFANA_DASHBOARD_URL adds a link to the Grafana
dashboard for anything older.

## Weekly summary for admins

Once a week Hearth mails its admins a short summary, through the same mail
settings as invitations (MAIL_*). At the top, "Needs your attention" lists
real problems only; then each area has a few plain figures and a link to
its page in Administration. A quiet week says "Nothing needs your
attention."

Needs your attention. Each line is measured when the mail is made, never
read back from an older report, and a healthy server gets none:

- A certificate of Hearth's address or the Office engine's that is not
  valid, or that has less than a quarter of its lifetime left (at most 14
  days): ACME clients such as Caddy renew with a third left, so one this
  close failed to renew. An address Hearth cannot reach is noted in the
  System section, not listed as a certificate problem.
- Scheduled jobs: one-off jobs that failed for good in the week, recurring
  jobs whose latest run failed (one that failed once and ran fine since is
  not listed), and jobs waiting after three or more failed attempts.
- Uploads the virus scan refused in the week (also in the audit log, as
  security.virus_found).
- Personal storage or a space's library at 90% of its quota or more, and the
  file store's disk with less than 10% free (local storage only).
- Engines that do not answer: Office, the virus scanner, LiteLLM, Qdrant,
  Vaultwarden, LanguageTool and Talk's LiveKit, each only when set up.
  An engine is asked twice, 15 s apart, and listed only when both fail.
- 25 or more ERROR lines logged in the week, with the most frequent.

Backups are not in the summary: they are made by ops-ansible on the host,
whose state Hearth cannot read from its container.

The figures, for the seven days before the summary's time:

- People: accounts (enabled, guests included) with the change on the week
  before, sign-ins and how many people, failed sign-ins, accounts held
  back by the sign-in throttle, new app passwords, passkeys and phones.
- Files: storage used (personal, spaces' libraries) with the
  change, files added, public links created, links that expire in the
  coming week.
- Sharing and Spaces: shares with people, groups and teams, by mail and
  with other servers; spaces made, pages published and edited.
- Calendar: events added and changed. Notes: pages made and edited.
- Copilot: questions asked and by how many people, chats, actions
  confirmed. Counts only, never what was asked.
- System: the version each running instance runs and how long it has
  been up, the database's size, and the slowest requests (95th percentile
  and mean, by route, with at least 20 requests in the week).

The week's changes, request times and error counts are kept by Hearth
itself (tables stats_daily, stats_routes, stats_errors, stats_instances;
90 days): each instance adds its counts every five minutes, so they cover
the whole week across deploys and instances.

Administration, Weekly summary has one setting each: on or off (on by
default), the day and hour (Monday 08:00), the time zone (UTC), and who
gets it: all admins with an email address (the default) or a list of
addresses. "Send a preview now" mails the seven days up to now to your own
address at once. From the command line: `hearth digest preview --to
ADDRESS`, `hearth digest show`.

## WebDAV and the sync apps

Hearth answers at the addresses the desktop and phone sync apps, file
managers and rclone expect:

- Server address in the sync apps: `https://cloud.example`. The
  app opens the browser; sign in there and choose Grant access (login
  flow v2). The app gets its own app password.
- WebDAV: `https://cloud.example/remote.php/dav/files/<username>/`
  (or the older `/remote.php/webdav/`), with your username and an app
  password from Settings, App passwords. Your account password is not
  accepted there.
- MOVE and COPY never replace a folder the source is in (403), and an
  overwriting COPY that cannot be made leaves what was at the target.
- Chunked uploads, locks, favourites
  and custom properties work; litmus passes every suite. Hearth
  advertises chunks of at most 50 MiB, but the desktop sync client
  (3.16) does not keep to an advertised size: it sends a file over 100 MiB
  in chunks that start at 100 MiB and grow towards a minute's upload
  each, up to 5 GB. Behind a proxy that caps a request (100 MB is
  common), set the client's own chunk size and limit, both:
  `chunkSize=50000000` and `maxChunkSize=50000000` under `[General]` in
  the client's config file (for its command-line engine,
  `OWNCLOUD_CHUNK_SIZE` and `OWNCLOUD_MAX_CHUNK_SIZE`); the limit alone
  is raised to the chunk
  size. scripts/test-clients.sh shows the client with and without them.
  Chunks waiting
  to be joined count against the quota, and an upload of no announced
  length is received only as far as the quota has room.
- Times: `X-OC-Mtime: <Unix seconds>` on a PUT sets the
  file's time (answered `X-OC-MTime: accepted`; a time outside the range
  below, or one the storage cannot keep, leaves the file the time it was
  written, and is not answered so); a PROPPATCH of `{DAV:}lastmodified` (Unix seconds) sets a
  file's or a folder's. A folder's time moves on again when something in
  it changes (a file's time being set included), so a client copying a
  tree sets folders last, deepest first. A bad value (not a number, not
  after 1970, the year 10000 or later) refuses the whole PROPPATCH (409),
  and so does a time the file's storage cannot keep, the file keeping
  the time it had.
- A file fetched over WebDAV is always a download (`Content-Disposition:
  attachment`, with a sandboxing `Content-Security-Policy`): a browser
  pointed at a WebDAV address never shows an uploaded HTML or SVG file as
  a page of the site. Sync clients and file managers are not affected.

## The sync API (Hearth's own sync engine)

Hearth's own desktop and phone sync engine talks to the server through
`/api/v1/sync/` (docs/sync-api.md is the contract, version 1). The
other desktop and phone sync apps keep using WebDAV as above.

- Discovery: `GET /api/v1/sync/hello` gives the instance's id, the
  contract versions and features spoken, and the limits.
- Many small files in one request, each way (feature `batch`): a first
  sync of a folder of thousands of small files sends and reads them in
  batches of up to 256 files or 8 MB. Each file is still written, checked
  and answered on its own; clients built before the feature go on with
  one request a file.
- Connecting a device: the client asks for a grant and opens the browser
  at Hearth's Connect a device page; you sign in as always (with your
  second factor or passkey), see the device's name and where its request
  came from, and choose Allow. The request lasts two minutes, can be
  allowed once, and the page cautions when it came from another network
  than your browser; every new device is announced in your
  notifications. A device without a browser (a server) shows a short
  code and a link instead: you open the page on another machine and type
  the code; five wrong codes refuse the device. The device receives a
  token of its own (`hsd_...`) that opens
  only the sync API, your files over WebDAV and the event stream (which
  then carries bare wake-ups, never names). It renews itself every 30
  days; the old token keeps working for a minute after the new one's
  first use, and a copy used after that disconnects the device. Scripts
  and the phone app may use an app password or the app's sign-in
  instead, naming the device they speak for. Guests cannot sync.
- Settings, Devices lists every syncing device with its system, when and
  from where it was last seen; Remove ends its sign-in at once. Sign out
  everywhere, an administrator's password reset and disabling an account
  end them too; a password change does not.
- The change feed: a person's mounts (their files, shares, spaces'
  libraries, external storage), what changed in each since a cursor,
  whole listings in pages, one entry by id, and one long poll over every
  mount. A mount whose storage is down stays listed; its reads and writes
  answer "unavailable" naming it. A database restored from a backup is
  noticed (the restore guard) and every device lists its folders again;
  no id is ever given out twice.
- When an organisation's encryption policy for you changes (a policy set,
  loosened or removed, or you join or leave a group that has one), your
  own files' feed says so with the new policy, so a device sends again
  the folders it was refused under "required" (feature
  `policy-events`).
- Reading and writing by id, each with a condition: a file's bytes of
  the version named (`GET /sync/files/{id}/content`, with ranges),
  creating a file, replacing its content, changing its time or execute
  bit, making a folder, moving or renaming (optionally taking another
  file's place in one step), copying on the server and deleting. A
  write names what the device believes is there (an etag, a content
  hash, a folder's change number, or "nothing has this name") and is
  refused, with the present state, if it is not: of any number of
  devices changing one file at once, one wins. The same holds for
  WebDAV, the web app and Office, which write through the same path.
- A file is never seen half written: uploads are received out of sight,
  checked against the hash the device announced, and put in place in
  one step. What a write, a move or a delete displaces is kept as a
  version or in the trash before the answer. If the server stops in the
  middle of a change, it finishes the change when it starts again.
- Large files go up in upload sessions: numbered chunks of one fixed
  size (1 to 50 MiB), each checked against its own hash, sent in any
  order and resumed after a break (the session says which chunks it
  holds). The finish joins them, checks the whole file's hash and makes
  the file in one step, with the session's condition. It may be asked
  again at any time and makes the file once; a long join answers "still
  finishing" and goes on without the request. A session lives a day
  after its last activity.
- The hash check (`POST /sync/hashes/have`) tells a device which of its
  new files' contents a folder it syncs already holds, so it copies on
  the server instead of uploading. It answers for current files only,
  never for the trash or old versions.
- Block transfer: a file larger than 8 MiB is seen as a row of chunks
  cut by its content (512 KiB to 8 MiB, about 2.4 MiB on average), each
  with its SHA-256. A device sends the list of a file's chunks and then
  only the chunks the server cannot find in files that person can
  already read; the server builds the file from those and from parts of
  the files it has, checks every chunk and the whole file's hash, and
  commits it like any upload. For a download the device asks for the
  file's chunk list and fetches only the parts it lacks. A large file
  with a small change travels as one or two chunks instead of whole.
  Files stay whole and plain on the server: the chunk lists are an index
  that can be thrown away and made again, and only bytes on the wire are
  saved, not disk. One person's uploads never show what another person
  holds. Files in end-to-end encrypted folders and on external storage
  travel whole.

## Calendars and contacts in apps (CalDAV, CardDAV)

Phones, Thunderbird, DAVx5 and macOS find calendars and contacts from the
server address alone, with your username and an app password:

- Server: `https://cloud.example` (discovery through
  /.well-known/caldav and /.well-known/carddav). For apps that want the
  full address: `https://cloud.example/remote.php/dav/`.
- Calendars: `/remote.php/dav/calendars/<username>/<calendar>/`; address
  books: `/remote.php/dav/addressbooks/users/<username>/<book>/`, the
  addresses phones and calendar apps already know.
- Events, tasks, contacts, sync, free/busy, invitations, sharing (Apple's
  CalendarServer way and the oc:share way) and publishing work from the apps.
- A calendar as one file: open its address in a browser signed in, or
  GET it (`.ics` for calendars, `.vcf` for address books).
- Bringing in records (a copy from another server, a restored backup):
  `X-Hearth-Import: true` on a PUT or DELETE of an event, task or card
  stores it exactly as sent and schedules nothing, as a .ics import: no
  invitation, update, answer or cancellation goes to anyone. Reminders
  still ring, from now on only.
- The Hearth app sets up the phone's own Contacts, Calendar and
  Reminders itself, with an app password of their own ("Contacts and
  calendars (<device>)"), never your account password: on an iPhone,
  iPad or Mac as a configuration profile downloaded once from a link
  that lasts ten minutes, on Android as a system account with no other
  app needed. Revoking that app password (in the app or in Settings)
  disconnects them.
- The same profile downloads from the web too: Settings, App passwords,
  Phone profile, after confirming your password. Opened in Safari on an
  iPhone or iPad, the link offers to install it; it works once.
- The profile also sets up the phone's Mail app with the person's Hearth
  Mail mailboxes over Exchange ActiveSync (push). Every mailbox they have
  in Mail that lives on Hearth Mail is offered and ticked, the ones they
  own first; a profile carries at most 20, so past 20 the rest are
  offered unticked to swap in. Every mailbox they own signs in with the
  profile's one app password, which is then made with the Mail scope
  (mail, contacts and calendars, never files), when both hold: Hearth's
  mail channel is set up (MAIL_SERVICE_KEY_FILE), and Hearth Mail has
  "Hearth App Passwords Only" on for that mailbox's domain. Until then,
  and for any other chosen mailbox (a shared one linked with its own
  password), the mailbox gets an app password of its own on the mail
  server. On a domain with that switch on, a mailbox the person does
  not own is not offered: an admin assigns it to them. Downloading again with another choice replaces the installed
  profile. Revoking the profile's app password ends all its mail: Hearth
  refuses it for the mailboxes they own, and tells the mail server to
  stop reusing its earlier yes at once, and the other mailboxes'
  passwords are revoked within seconds. The same happens when the
  person is disabled, deleted or has their password reset. Other mailboxes (Gmail and the like) are never put in
  the profile. Mail in phone profiles is on by default; an admin can
  switch it off (Administration, Mailboxes).
- When the person's mailboxes sign in with the profile's Hearth app
  password (the mail channel on and Hearth Mail checking that domain's
  passwords with Hearth), the first of them, their own, is one Exchange
  account on the phone for mail, calendars, contacts and reminders, which Hearth Mail's ActiveSync
  bridge reads and writes in Hearth, and the profile has no separate
  contacts and calendars accounts. Otherwise the profile keeps those two
  accounts and every Exchange account is mail only. The phone's Notes app
  is not synced. Hearth Mail's bridge must point at Hearth with
  `HEARTH_MAIL_DAV_URL=http://hearth:8080/remote.php/dav`,
  `HEARTH_MAIL_DAV_AUTH=passthrough`, `HEARTH_MAIL_DAV_SCHEDULING=server`,
  `HEARTH_MAIL_DAV_MISSING_FOLDERS=leave` and
  `HEARTH_MAIL_DAV_PRIVATE_NETWORK=true` (docs/mail-integration.md, section
  7.5).
- The profile is signed when the server runs the profile signer (below),
  so iOS and macOS show it as Verified with the server's name instead of
  Unsigned.

### Signing the contacts and calendars profile

A small service of its own, hearth-signer (cmd/hearth-signer), holds the
signing key; Hearth never does. Hearth sends it each profile over an
internal network with a shared secret, and it signs only a profile that
sets up Contacts and Calendar accounts for this server and Exchange mail
accounts on Hearth Mail, over TLS: nothing else (no certificates, device
management, VPN, Wi-Fi or restrictions),
at most 64 KB, a few a second at most, each signing a line in its log.

Which certificate signs is chosen in Administration, Profile signing:

- Server certificate (the default): the TLS certificate of Hearth's own
  domain, read from the reverse proxy's storage, read-only, and read
  again within a minute of a renewal. Anyone with a public certificate
  (Let's Encrypt) gets this with no Apple account: iOS shows the profile
  as Verified, with the domain's name.
- Uploaded certificate: a .p12 or .pfx file with its password, or PEM
  (an Apple distribution certificate, say, or another code-signing
  certificate). It is kept only in the signer. iOS shows it as Verified
  if its chain reaches a root the device trusts.
- Unsigned: as without a signer.

When the chosen certificate cannot sign (no public certificate, as on a
home network with a self-signed one; expired; another name), when
Unsigned is chosen, or when there is no signer, the profile goes out
unsigned and installs the same accounts; iOS then shows Unsigned on its
install screen, and the app says nothing more about it.

When a signer is set up but refuses the profile or does not answer, the
download fails: Safari shows "The profile could not be signed", the
link's app password is revoked, and Hearth's log says why. The profile
is never served unsigned in that case.

Running the signer (deploy/docker-compose.yml, service hearth-signer, as
an example): build it with `docker build -f deploy/signer/Dockerfile .`,
put it on a network shared with Hearth's web process only, give both the
same secret file (32 characters or more), and point it at the
certificate:

| Setting | Meaning |
| --- | --- |
| SIGNER_DOMAIN | Hearth's host name (required); the certificate must name it, and the profile's contacts and calendar accounts must point at it |
| SIGNER_MAIL_HOST | Hearth Mail's host name (the host of MAIL_PROVISION_URL, without https://); the profile's mail accounts must point at it. Unset, a profile with mail accounts is refused, so set it whenever Mail in phone profiles is on |
| SIGNER_SECRET_FILE | The shared secret (required) |
| SIGNER_STATE_DIR | Where the choice and an uploaded certificate are kept (required; a volume of its own) |
| SIGNER_LISTEN | Where it listens (default :8090) |
| SIGNER_CERT_FILE and SIGNER_KEY_FILE | The certificate chain and key as PEM files |
| SIGNER_CADDY_DIR | Caddy's data directory; the signer finds certificates/<issuer>/<domain>/<domain>.crt and .key there |
| SIGNER_TRAEFIK_ACME | Traefik's acme.json |

Set one of the last three, or none (then only an uploaded certificate
signs). Where each proxy keeps the files, to mount read-only:

- Caddy: its data directory, /data in the official image
  (/root/.local/share/caddy when Caddy runs as root on the host,
  /var/lib/caddy/.local/share/caddy for the Debian package):
  SIGNER_CADDY_DIR. Caddy keeps the key readable by its own user only,
  so either run the signer as that user or, better, copy the domain's
  .crt and .key into a folder the signer's user owns after each renewal
  and use SIGNER_CERT_FILE and SIGNER_KEY_FILE (this server does: a path
  unit on Caddy's file copies it into deploy/data/signer-cert).
- Traefik: the acme.json its certificate resolver writes
  (certificatesResolvers.<name>.acme.storage, often /letsencrypt/acme.json):
  SIGNER_TRAEFIK_ACME.
- nginx or Apache with certbot: /etc/letsencrypt/live/<domain>/fullchain.pem
  and privkey.pem. Those two are links into /etc/letsencrypt/archive, so
  mount /etc/letsencrypt whole, read-only, and set SIGNER_CERT_FILE and
  SIGNER_KEY_FILE to the live paths.

Hearth's settings: SIGNER_URL and SIGNER_SECRET_FILE, in the web process
only (Settings, below).

## Invitations, reminders and subscriptions

- Invitations: saving an event with attendees invites them. People with
  an account get it in their calendar and schedule inbox; everyone else
  gets mail with the event attached and accept, maybe and decline links.
  Changes send updates, removing someone or deleting the event cancels,
  answers come back to the organizer. An invitation a phone's mail account
  files already answered sends the answer too, unless the meeting is
  over or cancelled; moving an event between calendars from the phone
  sends nothing, and deleting it there declines after two minutes. CalDAV clients that schedule
  themselves (SCHEDULE-AGENT=CLIENT) are left alone.
- Meeting rooms and other resources: an account invited as a room
  (CUTYPE=ROOM or RESOURCE) accepts when it is free and declines a clash.
- Free/busy for several people at once, for finding a time.
- Reminders at their time, to the second: a notification, or a mail for
  email reminders.
- Calendar subscriptions (webcal or https), refreshed on their interval.
- Published calendars: a read-only page and a feed at
  /p/calendar/<token> and /p/calendar/<token>.ics.

## Calendar

The Calendar app (web/src/screens/calendar) works on the calendars in
internal/pim through these operations (internal/httpapi/events.go):

| Operation | What |
| --- | --- |
| GET /pim/events?from=&to=&calendars= | every occurrence in a range (at most a year), repeating events expanded |
| GET, PUT, DELETE /pim/calendars/{id}/events/{uri} | one event; `recurrenceId` picks an occurrence, `scope` is all, this or following |
| POST /pim/calendars/{id}/events | a new event |
| POST …/events/{uri}/move, …/respond | to another calendar; one's answer to an invitation |
| POST /pim/calendars/{id}/import, GET …/export | .ics in (the body, up to 20 MB) and out |
| POST /pim/free-busy, GET /pim/attendees?q= | busy times of people here; people and contacts to invite |
| GET, PUT /me/timezone | the time zone the calendar shows (Settings, Time zone) |

An event saved with `talkMeeting: "new"` gets a Talk meeting: the event
comes back with its token in `talkMeeting` (stored as the
X-HEARTH-TALK-MEETING property) and the link in its location, address
and description. Saving it with `talkMeeting: ""` takes the link out and
ends the meeting. Moving, cancelling or deleting the event, from the web
or a calendar app, moves or ends the meeting (internal/app
talkmeetings.go). The meeting's page is /meet/<token>; its operations
are under /talk/meet/{token} (internal/httpapi/talk_meetings.go).

Keyboard: t today, d day, w week, m month, a (or l) agenda, the arrows
(or j, k, n, p) for the next and previous, c a new event. On a touch
screen press and hold an event to drag it. A person card's "Schedule a
meeting" opens /calendar/new?attendee=<address>.

On a phone the event editor is a page of its own: Close, the title and
Save in a bar on top, the date and time on one row. An event of a
subscription or of a calendar shared to read only opens as its details,
with Copy to my calendar. Closing the editor with changes not saved
(Close, Escape, the back gesture) asks first.

## Appointments

Booking pages and date polls, as Microsoft Bookings and Calendly
(internal/appointments, web/src/screens/appointments).

- Booking pages: a name, an address (/p/book/<address>), one or more
  lengths, a place, a video meeting link to an outside service, or a Talk
  meeting made for each booking (its link in the event, both mails and
  the booking's page; it moves and ends with the booking), questions to
  ask. Free times come from your free time
  in the calendars you choose, inside weekly hours and dates with their own
  hours, with buffers before and after, a minimum notice, a most per day,
  how many days ahead and how far apart start times are.
- The booking page needs no account and works on any phone: one request,
  its style and script inside it, times shown in the visitor's own time
  zone. The booker gets a confirmation mail with the event attached and
  links to change the time or cancel, and a reminder before the meeting.
  The booking is an event in your calendar with the booker as attendee;
  moving or deleting it in Calendar moves or cancels the booking.
- Two people booking the last free time at once: one gets it, the other
  is told it is taken.
- Date polls: propose times, share the link (/p/poll/<token>); people
  answer yes, maybe or no with their name (an email is optional) and can
  change their answers later. You see everyone's answers and turn the best
  time into an event that invites everyone who gave an address.
- One limit on the public forms: 30 submissions per link in 10 minutes.
- Mail goes through Hearth's mail settings (MAIL_*), never to example or
  placeholder addresses.

| Operation | What |
| --- | --- |
| GET, POST /appointments/pages; PUT, DELETE /appointments/pages/{id} | your booking pages |
| GET /appointments/bookings; POST /appointments/bookings/{id}/cancel | your coming bookings |
| GET, POST /appointments/polls; GET, PUT, DELETE /appointments/polls/{id} | your polls with their answers |
| POST /appointments/polls/{id}/schedule; DELETE …/votes/{vote} | close a poll on a time; remove someone's answers |

In Calendar, an invitation to a repeating event is answered for one
occurrence or for the whole series.

## Layout

```
cmd/hearth            the one binary: serve, migrate, openapi, user create and delete, healthcheck
cmd/hearth-signer     the profile signer, a service of its own (internal/signer)
internal/app          wiring: connects the services and builds the HTTP handler
internal/config       every setting, read from the environment
internal/db           Postgres: migrations (goose), queries (sqlc), store (generated)
internal/auth         sign-in, two-factor, passkeys, app passwords, sessions
  password            argon2id, and versioned PHP password_hash formats (phphash.go)
  totp, session, throttle
internal/mobileconfig the Apple configuration profile for the system's contacts and calendars
internal/signer       the profile signer (cmd/hearth-signer): checks and signs that profile; api the wire contract
internal/signerclient Hearth's side of the signer
internal/users        accounts and groups
internal/teams        teams
internal/notifications, internal/events (live stream over Valkey pub/sub)
internal/audit        the append-only audit log
internal/storage      the storage interface; local and s3 backends; storagetest
internal/httpapi      the HTTP API on Huma; one access check for every operation
internal/web          serves the web app with the first screen's data in the page
internal/webdav       WebDAV (/remote.php/dav/files, uploads, locks, properties)
internal/ocs          the sync apps' other endpoints (status, OCS capabilities, login flow v2)
internal/theming      the instance's and each person's theming, the brand ramp, the theme stylesheet
internal/observe      logs, metrics, error reports
web/                  the web app: React, TypeScript, Vite; Playwright tests in web/e2e
  src/modules         one registration per part of Hearth (docs/design.md, "How to add a module")
  src/styles.css      the design system's tokens (docs/design-system.md) and the shared pieces
  src/ui/layout.tsx   the frame every app is drawn in
  src/ui/selection    selecting rows in every list: the model, the hook, the box and the bar
deploy/               the compose project for cloud.example
```

The OpenAPI document is generated from the code: `hearth openapi`, or
`GET /api/v1/openapi.json`. Every operation carries `x-access`, the rule
that decides who may call it, and `security`, the ways it may be signed
(browser session, app session, app password, sync token, SCIM token),
derived from the same rule; SCIM's routes are in it too. The API's guide
(signing in, app password scopes, errors, rate limits, pages, events,
webhooks, versions and deprecation, with curl examples) is
docs/manual/admin/api.md, also under Help.
TestEveryRouteDocumented fails on a route under /api/v1 missing from the
document, and TestAPIContract checks answers against it.

## Sharing

A share points at a file or folder; the person who receives it sees it in
their own files and may move it or leave it. A share never gives more
than its maker has, and only someone with the share permission may share.
What someone shared on, a link included, ends when their own access ends
and is narrowed when it is narrowed.
Guests can receive shares but not make them.

Public links open at /s/<token>. A link's password is asked once per
browser; wrong guesses count against the visitor's address and the link,
as sign-in does. A download limit counts full downloads (and zips); viewing
in the page does not. An upload-only link (a drop folder) lets visitors
upload without seeing anything; their files never replace what is there.
A link's visitor sees none of the owner's stars, tags or share marks,
cannot set them, and cannot delete or move the shared folder itself.
An upload through a link says its length first and is held to it, and to
the room the owner's storage has left, chunk by chunk.
The sync apps and other servers read shares over WebDAV at
/public.php/webdav (the token as user name, the password if any) and
/public.php/dav/files/<token>/. A link's download limit counts there too
(each file fetched from its start is one download), and a link that
hides downloads, or whose maker's files are watermarked for links, gives
no file there at all: WebDAV has only the stored bytes to give.

Other servers find Hearth at /ocm-provider/ and /.well-known/ocm and offer
shares to /ocm/shares; a person here accepts or declines them in Files.
An offer names its recipient by username. The answer is the same whether
that account exists or not, an offer that is already there is never
changed by a second one, and each name takes at most 30 offers in ten
minutes.
To share with someone elsewhere, type name@server in the sharing panel.

## Encryption

People turn encryption on per folder (or for their whole account), in the
folder's details, tab Encryption. Nothing already stored is encrypted
until its owner turns it on. Two levels:

- Encrypted at rest: every file in the folder is stored encrypted
  (AES-256-GCM in 1 MiB chunks), each with its own key, wrapped by the
  owner's key, which the server's master key protects. Protects against
  stolen disks, leaked backups and storage providers. Previews, search,
  sharing, WebDAV and the sync apps keep working. Turning it on or off
  converts the files already there in the background. A library that was a
  team folder can be encrypted by its editors, as the team folder could. Settings, Encryption, has the whole-account
  switch.
- End to end: files and their names are encrypted in the browser before
  they are uploaded; the server stores random names and sealed bytes and
  cannot read them. Each person sets up keys in Settings, Encryption: a
  passphrase, and a recovery key shown once. Keys are post-quantum hybrid
  (ML-KEM-768 with X25519), folder metadata is signed (Ed25519), and the
  passphrase is stretched with Argon2id. A folder is shared with people
  (not links, groups or teams) by wrapping its key for each; removing
  someone gives the folder a new key for what comes after. Only for an
  empty folder. Not available in end-to-end folders: server previews,
  search, the Copilot, Office editing and the desktop and phone sync apps.
- Public links in end-to-end folders (Share link on a file or folder, or
  on the folder itself): the key is in the link's address after the #,
  which browsers never send, so the server stores only sealed data. The
  person opening it sees pictures, PDFs, text and video (streamed) in
  their browser, a folder's names, and downloads when allowed. Options:
  a password (both the address and the password are needed), an end,
  view only, revoke. Removing someone from the folder ends its links.
  The organisation's sharing policy applies. The page loads nothing from
  other sites and sends no Referer.

The end-to-end level has not been independently reviewed yet. One Rust
core (crypt/) does the cryptography, compiled to WebAssembly for the
browser (bulk AES through WebCrypto) and ready for the phone app through
UniFFI. The formats are in docs/encryption.md, the threat model in
docs/decisions.md, the speed in docs/performance.md.

Keep MASTER_KEY_FILE safe and apart from the backups: files encrypted at
rest cannot be restored without it. Hearth's own backup keeps a copy of
it only encrypted to an age key you hold (Backups).

## Backups

Administration, Backups. The server's own backup, made with restic
(encrypted, deduplicated, compressed):

- Where: a folder on the server (inside BACKUP_LOCAL_ROOTS), S3 or
  compatible (MinIO), Backblaze B2, Scaleway Object Storage, or SFTP
  (checked against the server's host key; restic reaches it through
  Hearth's own SFTP client, and the repository is laid out as restic's
  own, so plain restic opens it). Check makes the repositories and opens
  them.
- What: each part declared by the module it belongs to, so a new module's
  state is backed up by itself. The database (every table, one
  consistent snapshot, with each table's rows and checksum), the file
  store (files, versions, trash, libraries, Office fonts;
  thumbnails and unfinished uploads left out), Valkey (sign-in sessions),
  Passwords' Vaultwarden folder (copied consistently while it runs). The
  page lists what each part holds and what is left out and why.
- The master key is never in the backup. With an age public key given,
  a copy of it, encrypted to that key, is kept in a second repository
  beside the first, with its own password: the backup, even with its
  restore kit, opens nothing encrypted at rest without your age
  identity.
- When and how long: nightly at a time of your choosing; the newest run
  of each of so many days, weeks, months and years is kept (7, 4, 12, 3
  by default); forgotten runs' space is freed weekly. An upload limit.
- The weekly restore test: the newest run restored into throwaway
  places (the database into a database of its own, every table's rows
  and checksums compared, the at-rest keys opened; up to 200 files
  restored and their contents checked against the hashes the database
  holds; the other parts read through; a twelfth of the repository's
  data read). Admins are notified when a backup or a test fails.
- Restore one person's files or one folder from any kept run, into a
  new "Restored <date>" folder of a person's files, never over anything
  there. Folders encrypted end to end are left out (only their owner's
  keys open them).
- Runs, tests and restores are jobs of their own lane: one at a time
  across instances, restic at the lowest processor and disk priority
  with BACKUP_THREADS processors.
- The restore kit (a JSON file: where the backup is, the target's
  secrets and the repositories' passwords): download it once and keep it
  offline. With it and your age identity a new server is restored:

```
# On the new server, with an empty database and file store:
hearth backup restore-key --kit kit.json --identity age-identity.txt --out secrets/master.key
hearth backup restore-server --kit kit.json --vaultwarden-dir data/vaultwarden
```

restore-server loads the newest run (or --run ID) into the empty
database, file store, Valkey and Vaultwarden folder, migrates, and gives
every storage a new sync epoch. The sync guard's folder
(SYNC_LINEAGE_DIR) is left as it is, never restored: it must not match
the restored database. On the live server the Ansible path is
ops-ansible's restore playbook (its own nightly backup); Hearth's own
backup is the second, independent copy.

Personal backups, in Settings, Backups: each person copies all their own
files, or folders they choose, to storage of their own: S3 and
compatible (Backblaze B2, Scaleway, MinIO), WebDAV, another Hearth or compatible server, SFTP,
Google Drive, OneDrive (through the same consent flow as external
storage).

- Plain, readable copies laid out as in Hearth; nothing is restored
  through Hearth, the person browses their target.
- Optional encryption to the person's own age public key: each file is a
  standard .age file (`age -d -i key.txt file.age`); Hearth holds nothing
  that can open it, and says once that a lost key is a lost backup.
- Only the person's own files: never shares, spaces' libraries or external
  storage; folders encrypted end to end are left out.
- Incremental: only files that changed since the last run are copied;
  each file is recorded as it is written, so a run that stops goes on
  where it stopped. Optionally copies of deleted files are removed too.
- Gentle: one backup at a time across the server, as background work
  that waits while the server is busy, within the admins' hours
  (01:00-07:00 by default) at the admins' bandwidth (4 MiB/s by
  default); "Back up now" runs at once. Files are read as saved, so
  nobody editing is held up.
- The target's secrets are sealed with the master key. The person is
  notified when a backup has failed three times in a row.

## Contacts and tasks

Contacts and tasks live in the same store as calendars (Postgres), so the
web app, phones and desktop apps (CardDAV, CalDAV) see one set of data.

- A contact is kept as the vCard a client sent. Editing it in Hearth
  rewrites only the fields changed; everything else on the card (labels
  from an iPhone, X- fields) stays exactly as it was.
- Groups are the card's CATEGORIES, as DAVx5 and phones use them.
- Photos are cropped square and stored in the card. Lists ask for small
  versions, cached by the browser.
- Import takes vCard 2.1 (old Android and Nokia exports), 3.0 and 4.0. A
  card whose UID is already in the address book is updated, not added
  twice.
- Duplicates are cards with the same email address, the same phone number
  (its last nine digits), or nearly the same name. Merging keeps every
  distinct field on the card chosen and deletes the others.
- Task lists are calendars that hold tasks, so iPhone Reminders,
  Thunderbird and DAVx5 sync them. A subtask is a task with RELATED-TO
  pointing at its parent; priority is PRIORITY 1, 5 or 9 as Apple writes
  it; a due time keeps its time zone; a repeat is an RRULE; a reminder is
  a VALARM, delivered as a notification and to your phone. A section is
  X-HEARTH-SECTION, kept even when a phone writes the task back without
  it. Editing a task in Hearth leaves every other property on it as it
  was.
- Completing a repeating task moves it to its next date that has not
  passed, keeping its wall-clock time across summer time; a reminder set
  for a moment moves with it.
- Every account has an Inbox, a list of tasks only, made the first time
  its calendars are listed (in the browser or by a phone) or a task needs
  somewhere to go; a list already called Inbox is used instead. A task
  added with no list goes to the Inbox, or to the default list chosen in
  Settings, Tasks. A deleted Inbox comes back only when a task needs it.
- The last calendar with events and the last address book cannot be
  deleted; lists of tasks only, the Inbox among them, can.

## Browsers

- Safari and iOS Safari 18 and later, Chrome, Edge and Android WebView
  109 and later, Firefox ESR 128 and later.
- Newer JavaScript built-ins that the PDF viewer and other parts call are
  filled in where a browser lacks them, loaded only with the screens that
  need them; the build fails when new code uses one that is not.

## Building

```
scripts/build-crypt.sh                 # the encryption core as WebAssembly (web/src/crypt/pkg)
scripts/build-pdf-engine.sh            # the PDF engine and its OCR models (pdf/bin), for tests
scripts/build-ocr-helper.sh            # the text recognition helper and its models (ocr/bin), for tests
scripts/build-pdf-text.sh              # the PDF text editor's engine as WebAssembly (web/src/screens/pdf/textedit/pkg)
scripts/build-image-engine.sh          # the picture engine (imageops/bin), for tests
scripts/fetch-typst.sh                 # the typst compiler the image ships (typst/bin), for tests
scripts/build-onenote.sh               # the OneNote reader as WebAssembly, embedded in the binary
cd web && npm ci && npm run build      # builds into internal/web/dist
go build ./cmd/hearth                  # the binary, with the web app inside
docker build -t hearth .               # or the image
```

After changing the API, `npm run gen:api` in web/ regenerates the web app's
types, and `sqlc generate` regenerates internal/db/store after a change to
internal/db/queries.

## Look and theming

Every app is drawn in one frame: the header, the navigation on the left,
the content and a sidebar for an item's details. The header has no colour
of its own: the launcher's button, the name, the open app's name, search,
the Copilot, notifications, Settings and the account. On a phone the navigation slides in
from the toggle at the top left. Menus close on a click outside them or
Escape. Icons are Material Design Icons; the font is the system's.

The apps:

- The launcher (the nine dots, or Ctrl+K; Cmd+K on a Mac) opens at once
  and is the one place to switch apps: a find field, the apps opened
  last, the first eight apps of one order (Dashboard, Mail, Calendar,
  Contacts, Tasks, Files, Notes and so on, unless you set your own) and
  the files changed last. "All apps" shows every app under Communicate,
  Organise, Work, Media and Tools.
- Type in the find field to list apps and files by name;
  the arrow keys and Enter open one, Escape closes. "/" puts the cursor
  in the header's search, which looks inside everything.
- Nothing is made from the launcher: new files come from Files' New
  menu (upload files or a folder; a new folder, text file, Markdown
  file, document, spreadsheet, presentation, Typst document or PDF),
  and each app makes its own things (a message, an event, a card) from
  its own New button.
- On a phone the launcher is a full-screen sheet; back closes it.
- The account card (your picture, top right): Manage account, the space
  you use, Administration for admins, the theme, Sign out.
- Smaller parts live inside the app they belong to: Signing in PDF, the
  Library in Files, Office documents open from Files. The Copilot is the
  header's panel.
- Settings, Appearance, Apps: drag the apps into your own order (mouse,
  touch, or the arrow keys on a row's handle) and switch off the ones you
  do not use. A hidden app still opens by its address and from search.
  Reset returns to the instance's order, which admins set in
  Administration, Theming.

![The launcher: a find field, New, recent apps, the apps and recent files](docs/screenshots/app-menu.png)

Theming:

- Administration, Theming: the name, slogan, primary colour, the sign-in
  design and its background (a colour or an image; the signed-out
  pages only: the signed-in pages stand on neutral surfaces), logo,
  header logo, favicon, the legal notice and privacy links, whether
  people may choose their own colour, the default Home layout and the
  apps' default order.
  The screen shows the values in use (Hearth's defaults are
  the name Hearth and the colour #0082c9) with a reset for each.
- The apps stand on calm neutral surfaces: a quiet grey page, white (in
  dark themes, dark grey) panels, menus and dialogs with clear edges. The
  primary colour marks buttons, selection, links and focus; the
  background colour or picture is shown on the sign-in pages.
- Settings, Appearance: system, light, dark, high contrast or dark high
  contrast; a font for dyslexia; the Home layout; one's own colour. As
  in Google Workspace, nobody puts a picture of their own behind the
  apps.
  All of it is kept with
  the account, so every device follows it, and arrives with the page.
- Three sign-in designs to choose from in Theming, with a live preview
  at desktop and phone size: Split (the default; the form beside a
  collage of Hearth's own screens, made from the app itself), Card (a
  white card on a quiet page, one step at a time) and Photo (a different
  landscape each day behind a card, the name in a serif). The admins'
  background colour or picture takes each design's own ground; no text is
  ever written on a picture.
- Every design signs in with a password, a passkey (also offered in the
  username field's suggestions) and the second step, keeps every text at
  WCAG AA in light and dark with any primary colour, and works at phone
  size with the keyboard open. A public link's password page and its
  "not found" page use the same design.
- Button and link colours are worked out from the primary colour so text
  on them stays readable, whatever colour is chosen.
- The desktop and phone sync apps read the name, colours and logo from the
  capabilities and colour themselves to match.

| Sign-in: Split | Sign-in: Card | Sign-in: Photo |
| --- | --- | --- |
| ![The split sign-in page: the form beside a collage of Hearth's screens](docs/screenshots/sign-in.png) | ![The card sign-in page: a white card on a quiet page](docs/screenshots/sign-in-card.png) | ![The photo sign-in page: a card over a landscape](docs/screenshots/sign-in-photo.png) |

| Theming (admins) | Appearance (everyone) |
| --- | --- |
| ![The Theming settings: name, slogan, colours, background, links and images](docs/screenshots/theming.png) | ![The Appearance settings: theme, dyslexia font, Home layout, the apps' order and colour](docs/screenshots/appearance.png) |

## Home

The first page after signing in, in one of three layouts each person
picks in Settings, Appearance (the admins choose the default in
Theming):

- Files first (the default): Upload, the files you worked on with who
  did what and when ("Tomás edited · 25 min ago") and where they are,
  chips to narrow them by kind, what others share with you, your
  favourites, and beside them the agenda, tasks, Deck cards, unread
  mail, notes and the storage meter by kind.
- Overview: storage used, files, what you share and the devices you
  are signed in on, then tables for storage by kind, recent activity,
  what you share, devices, calendar, tasks and teams. The same page is
  Settings, Account.
- Today: what is next (with how long until it starts), what is due,
  unread mail, notes and the files you were working on, under one line
  that counts the day. "Summarise my day" opens the Copilot with that
  question, ready to send.

A file's folder ("Documents › Taxes") shows as its tooltip on a computer
and in its second line on a touch screen, in every layout's lists of
files.

Upload is a menu: files, a folder, a file from a link, and Choose folder
for one upload elsewhere. Uploads go to the upload folder, shown beside
Upload and changed there with the folder picker (also in Settings, Files
and Customize): the top of your files until you pick another.

A new account sees its first steps instead of empty boxes. Customize
orders and hides the sections, one choice for all three layouts, kept
with the account. Things are made inside each app (Files' New menu,
Calendar's, and so on), never from Home. Home draws from data that comes
with the page, so it asks for nothing before it can be used. Its dates
and times are in your time zone (Settings, Time zone) as Calendar's
are, the device's only when none is set.

## The phone app

Hearth's phone app (iOS and Android, a separate repository) signs in
through the same steps as the web, second factor included, sending
`X-Hearth-Client: app` with each step. It then gets its session token in
the answer instead of a cookie and sends it back as
`Authorization: Bearer <token>`, to the API and to WebDAV alike. The app's
sign-in lasts as long as it is used: it ends only after
APP_SESSION_IDLE_DAYS unused, on signing out, on "sign out everywhere" or
a password change. It shows in Security's session list as an app.

Notifications reach the phone as push notifications, straight to Apple
(APNs) and through Firebase Cloud Messaging for Android. The app
registers its push token with `POST /api/v1/push/devices`; the token is
bound to the app's session, so signing out stops the pushes.
`POST /api/v1/push/test` sends a test notification to one's own phones.

## The native apps

Hearth's native apps (iPhone, iPad and Mac; Android) sign in the same
way. The server also gives them:

- Passkeys and links: `/.well-known/apple-app-site-association` and
  `/.well-known/assetlinks.json` name the apps (Apple team BCNM824X74,
  bundle and package com.maintainer.hearth, the Android signing key), so
  the systems offer Hearth's passkeys and saved passwords in the apps
  and open public links (`/s/...`) and Files links (`/files/...`) in
  them. Passkeys made in the Android app are accepted with the app's
  own origin (`android:apk-key-hash:...`). These identities are fixed in
  internal/nativeapp, not settings.
- Links open in the app when it is installed, on the web otherwise:
  public links, Files (folders, files, the reader), Talk rooms, Mail and
  Calendar. Admin, Office's editor, the web's sign-in links, Connect a
  device, a signer's link and the public pages stay on the web.
- Sign-in links come back where the sign-in began: a guest's code mail
  links to `/app/signin/code` when the code was asked for in the app and
  to `/signin/code` when it was asked for in a browser. The device that
  asked signs in from its link by itself; any other device shows the
  code, says where to continue, and can sign in there instead.
- Web screens signed in: `POST /api/v1/auth/web-ticket` (the app's
  Bearer session only) answers `201 {"ticket", "expiresIn": 60}`; the
  app's web view posts the ticket as a form (`ticket`, `next`) to
  `POST /api/v1/auth/web-ticket/exchange`, which sets the ordinary
  session cookie and answers 303 to `next` (a path of this site). A
  ticket works once within 60 seconds; a refused one lands on the
  sign-in page. The web view's session ends with the app's sign-in.
- Web screens in the app's frame: the web view's user agent ends with
  `HearthApp/<version>`, so the page leaves out its own header, and the
  app sets the CSS variable `--app-bottom-inset` on the page to the
  height of whatever it draws over the page's foot (the iPhone's tab
  bar and home indicator, Android's gesture bar). The page's last
  content and its foot bars (sheets, toasts, composers, the selection
  bar) keep above it. Back in the app's bar walks the page's history.
- Versions: every `/api/v1` answer carries `X-Hearth-API: 1`. The apps
  send `X-Hearth-App: <ios|ipados|macos|android>/<build>`; a build below
  its NATIVE_MIN_BUILD_* is answered 426 `app_update_required`, and
  `GET /api/v1/apps/native` says `{"api": 1, "minBuild": {...}}` to any
  build. Requests without the header are never refused for it.
- Get the apps (Administration): Hearth serves its own app builds from
  APP_RELEASES_DIR, which a release script on the host fills; Hearth
  only reads it. Hearth and Hearth Talk each have their own part (named
  when both have builds); in each, a platform's latest build first, older
  versions below, with version, build, date, size and commit; Android
  builds download, iOS builds install ad hoc on a registered device.
- The folder: `index.json` (`{"schema": 1, "releases": [...]}`, newest
  first; each release has app (hearth or talk; none means hearth),
  platform, version, build, commit, date, file,
  sha256, size, signer, bundleId), `update-android.json` and
  `update-ios.json` (the in-app updater's manifests; the desktop app's are
  `update-windows.json`, `update-macos.json` and `update-linux.json`) each
  with a `.sig` beside it (a base64 Ed25519 signature over the exact
  bytes), and the builds under `android/` and `ios/` (the desktop app's
  under `windows/`, `macos/` and `linux/`; they need no bundleId). The index is replaced by a rename
  and read again when it changes.
- The API: `GET /api/v1/apps/native/releases` (admins: the index's
  releases); `GET /api/v1/apps/native/releases/{android|ios|windows|macos|linux}/latest`
  (anyone signed in, the apps' tokens too: `{"manifest", "signature"}`,
  the manifest's exact bytes in base64, or 404);
  `GET /api/v1/apps/native/release-files/{path}` (anyone signed in: a
  path the index lists, also as one escaped segment, with ranges; any
  other path is 404). A sync device's token reads these two for the
  desktop platforms only (windows, macos, linux: their manifests and
  files under their folders), as the desktop app updates through its
  sync service; any other platform or path is 403 to it (`x-access`
  device-or-desktop-sync); `POST /api/v1/apps/native/releases/ios/install-link`
  (anyone signed in, `{"build"}` optional: `{"url":
  "itms-services://...", "expiresAt"}`). The link's manifest,
  `/app-install/{token}/manifest.plist`, and its IPA,
  `/app-install/{token}/Hearth.ipa`, need no sign-in: the token is an
  HMAC good for 15 minutes and for that one build. Installs need Hearth
  on https. These addresses stay open to an app below its minimum
  build, so it can update.
- Problem reports (Administration): the native apps send a person's
  problem report to the server: `POST /api/v1/apps/native/reports`
  (the app's own session only) with `{"platform":
  "ios"|"android"|"macos", "version", "build", "device", "text"}`, at
  most 64 KiB in all (413 `too_large` beyond), answered 201 `{"id"}`.
  The text carries the person's words and the app's error kinds and
  codes, never file names. Admins see them newest first (who, when,
  platform, version, build, device and the text) and delete them
  (`GET /api/v1/admin/app-reports`, `DELETE
  /api/v1/admin/app-reports/{id}`); a daily job deletes those older
  than 30 days.

## Adding a module

Each part of Hearth (Files, Mail, Calendar, Teams, Theming) is one module
with one registration in web/src/modules: its route and screen, its place
in the launcher and its group there, its navigation, settings and
admin sections, Home's sections, search, what it adds to Files (its
New menu entries among them), and, for a part that lives inside another
app, the section it adds to that app's navigation. On the server a module is a package under internal and one file of
API routes. A new module is one new registration, added to
web/src/modules/index.ts, and touches no other module. The steps are in
[docs/design.md](docs/design.md#how-to-add-a-module).

## Settings

All from the environment; a wrong value stops the server at start with
every mistake named.

| Setting | Default | Meaning |
| --- | --- | --- |
| PUBLIC_URL | (required) | The address people use; https, or http on localhost |
| DATABASE_URL | (required) | Postgres |
| DATABASE_MAX_CONNS | 20 | Pool size (Postgres's max_connections must cover every instance's pool plus about five each; README, "Database") |
| VALKEY_URL | (required) | Valkey (sessions, throttle, live events), e.g. redis://default:PASSWORD@hearth-valkey:6379/0 |
| VALKEY_PASSWORD | (deploy/.env) | Read by deploy/docker-compose.yml only, not by Hearth: hearth-valkey's requirepass, and the password in the compose file's VALKEY_URL |
| MASTER_KEY_FILE | (required) | File with 32 random bytes (hex or base64); seals TOTP secrets |
| STORAGE | (required) | local or s3 |
| STORAGE_DIR | | The folder, with STORAGE=local. Hearth keeps a small file named `.hearth-store` at its top (and at the top of an S3 store) and does not start when the database lists files but the store is empty and has no such file: a disk that is not mounted is never taken for a store whose files were all deleted. While the file is missing, nothing is recorded as deleted |
| S3_ENDPOINT, S3_BUCKET, S3_ACCESS_KEY, S3_SECRET_KEY_FILE | | With STORAGE=s3 |
| S3_REGION, S3_PREFIX | empty | |
| S3_USE_SSL, S3_PATH_STYLE | true, true | |
| HEARTH_ROLE | all | What `hearth serve` runs: web (the web app, the API, sync, the live events; no job), jobs (every job lane and timed job, the mail indexer; LISTEN answers only /healthz and /readyz) or all of it. A server with background work to spare its people runs one web and one jobs process of the same image (deploy/docker-compose.yml) |
| LISTEN | :8080 | Web app and API (with HEARTH_ROLE=jobs, the health checks only) |
| METRICS_LISTEN | empty (off) | Prometheus /metrics, never public |
| GRAFANA_DASHBOARD_URL | empty (no link) | The Grafana dashboard Administration, System links to |
| TRUSTED_PROXIES | empty | Addresses or CIDRs whose X-Forwarded-For is believed; behind a proxy on the Docker host, the gateway of every network the container is on. Without it every visitor has the proxy's address: the sign-in limit per address, the Security log and the Connect a device page's "another network" caution all need it |
| SESSION_IDLE_HOURS | 168 | A session unused this long ends |
| SESSION_MAX_DAYS | 30 | A session ends this long after sign-in |
| CONFIRM_MINUTES | 30 | How long a password confirmation lasts |
| APP_SESSION_IDLE_DAYS | 180 | The phone app's sign-in ends after this long unused; in use it never ends |
| PUSH_APNS_KEY_FILE, PUSH_APNS_KEY_ID, PUSH_APNS_TEAM_ID, PUSH_APNS_TOPIC | empty (iPhone push off) | Apple's push service: the team's .p8 key (a file), its key ID, the team ID and the app's bundle ID; set all or none |
| PUSH_APNS_VOIP_TOPIC | empty (calls ring only an open iPhone app) | Hearth Talk's VoIP topic (its bundle ID and `.voip`), for calls that ring a closed iPhone; needs the other PUSH_APNS_* settings |
| PUSH_FCM_SERVICE_ACCOUNT_FILE | empty (Android push off) | A Google service account's JSON key for Firebase Cloud Messaging |
| PUSH_WEB_VAPID_PUBLIC_KEY, PUSH_WEB_VAPID_PRIVATE_KEY, PUSH_WEB_VAPID_SUBJECT | empty (browser notifications off) | Web Push for browsers: a P-256 key pair (base64url, the 65-byte public point and the 32-byte private key, made together) and a `mailto:` or `https://` address the push services can reach the sender at; set all or none |
| PUSH_WEB_TEST_SERVICE | empty | Tests only: an http origin (the browser tests' stand-in push service) allowed beside the browsers' own push services; needs the PUSH_WEB_VAPID_* settings |
| NATIVE_MIN_BUILD_IOS, NATIVE_MIN_BUILD_MACOS, NATIVE_MIN_BUILD_ANDROID | 0 (any) | The oldest build of each native app the API still serves (the iPad app counts as iOS); an older one is answered 426 `app_update_required` |
| APP_RELEASES_DIR | (none: no builds served) | The folder of Hearth's own native app builds (index.json, the updater's signed manifests, the builds), read only; an absolute path |
| SIGNIN_FAILURES_PER_IP | 300 | Wrong tries one network (an IPv4 address or an IPv6 /64) may make over all accounts in the window: a flood ceiling; each account's own waits are fixed |
| SIGNIN_WINDOW_MINUTES | 15 | The network count's window, from its first wrong try |
| PASSWORD_HASHES_AT_ONCE | 4 | argon2 computations at once (64 MiB each) |
| PHOTOS | on | on or off: the Photos module |
| WEB_ASSETS_DIR, WEB_ASSETS_DAYS, WEB_ASSETS_MB | empty, 14, 1024 | A folder that outlives the container, shared by every web instance, where each release's web files are kept so pages opened before a deploy go on working (empty: none kept); how long a file no running release has is kept; the folder's size |
| IMMICH_CACHE_DIR, IMMICH_CACHE_MB | empty, 512 | Where the Immich picker's thumbnails are kept on disk (empty: none), and the most kept |
| PHOTOS_RATE_DAY, PHOTOS_RATE_NIGHT | 60, 600 | Background photo jobs each Photos lane may start a minute, by day and in the night window; what someone is looking at is never held back |
| JOBS_PAUSE_MEMORY_PERCENT, JOBS_PAUSE_CPU_PERCENT | 80, 90 | Background lanes wait while the server's memory or processors are this busy |
| JOBS_NIGHT_HOURS | 01:00-07:00 | The night window (HH:MM-HH:MM; empty: none) |
| JOBS_TIME_ZONE | UTC | The night window's time zone (also the backups' schedule's) |
| BACKUP_RESTIC | empty | The restic program (the image has /usr/local/bin/restic); empty turns the server's backup off |
| BACKUP_WORK_DIR | | restic's cache and a restore's staging, on disk; required with BACKUP_RESTIC |
| BACKUP_LOCAL_ROOTS | empty | Comma-separated folders a backup may go to on this server; empty offers none |
| BACKUP_VAULTWARDEN_DIR | empty | Passwords' Vaultwarden data folder (read-only is enough), for its part of the backup |
| BACKUP_THREADS | 2 | Processors restic may use (1 to 16) |
| BACKUP_TEST_DATABASE_URL | empty | An empty database for the weekly restore test; empty: it makes and drops one beside DATABASE_URL's (needs CREATEDB) |
| ERROR_REPORTS_SERVER_DSN, ERROR_REPORTS_WEB_DSN | empty (off) | GlitchTip project keys |
| ERROR_REPORTS_ENVIRONMENT | production | |
| FFMPEG_PATH | empty (off) | ffmpeg for video thumbnails; the image ships /usr/local/bin/ffmpeg |
| CLAMAV_ADDRESS | empty (off) | clamd's host:port for the virus scan on upload |
| TRASH_DAYS | 30 | Deleted items are kept this long |
| MAX_VERSIONS | 50 | Versions kept per file, after thinning |
| FILES_SCAN_MINUTES | 15 | How often files are compared with the disk |
| SYNC_GONE_DAYS | 90 | How long the sync feed keeps removal markers; a device away longer lists its folders again |
| SYNC_HASH_MB_PER_S | 16 | How fast files without a content hash, and large files without a chunk list for block transfer, are read in the background (it also waits while the machine is busy) |
| SYNC_TOKEN_IDLE_DAYS | 180 | A sync device that makes no request for this long is disconnected (0: never) |
| GUEST_IDLE_DAYS | 180 | A guest (someone outside, invited by address) with no sign-in for this long is switched off, and whoever shared with them told (0: never) |
| SYNC_RESTORE_GUARD | folder | Where the sync restore guard keeps its value, outside the database and the file store: folder (SYNC_LINEAGE_DIR, one machine) or kubernetes (a ConfigMap written through the cluster's API, SYNC_RESTORE_GUARD_CONFIGMAP). A database put back from a backup is found by it and every sync device lists its folders again. Each mode refuses the other's setting. deploy/docker-compose.yml names folder; the default is for older compose files |
| SYNC_LINEAGE_DIR | (required with folder) | A folder outside the database and the file store, kept out of backups and never written by a restore: the sync restore guard's value |
| SYNC_RESTORE_GUARD_CONFIGMAP | (required with kubernetes) | The name of the ConfigMap, in the pod's own namespace, that holds the guard's value. Hearth makes it with the pod's service account (get, create, patch) and labels it velero.io/exclude-from-backup; keep it out of every backup and never restore it |
| EXTERNAL_LOCAL_ROOTS | empty | Server folders admins may mount, comma-separated |
| CLAMAV_TIMEOUT_SECONDS | 120 | How long clamd may stay silent in a scan (taking a chunk or giving its verdict), not a limit on the whole upload; hearth.example uses 300 for bulk imports |
| CLAMAV_RETRY_SECONDS | 60 | In strict mode, how long an upload waits for clamd when it does not answer (a signature reload, a restart) before it is refused; 0 refuses at once. Also how long clamd may be silent before admins are told |
| MAIL_SMTP_HOST, MAIL_SMTP_PORT | empty (mail off) | The SMTP server; set with the rest of MAIL_* or not at all |
| MAIL_SMTP_TLS | | tls (port 465), starttls, or none (localhost only) |
| MAIL_SMTP_USERNAME, MAIL_SMTP_PASSWORD_FILE | empty | Login; the password read from a file |
| MAIL_FROM | | The sender, e.g. maintainer@example.org |
| MAIL_FROM_NAME | Hearth | The sender's name |
| MAIL_LINK_THRESHOLD_MB | 10 | Files larger than this go out as share links |
| MAIL_GOOGLE_CLIENT_ID, MAIL_GOOGLE_CLIENT_SECRET_FILE | empty | Gmail over IMAP with Google's sign-in; empty: app passwords |
| MAIL_MICROSOFT_CLIENT_ID, MAIL_MICROSOFT_CLIENT_SECRET_FILE | empty | The same for Outlook and Microsoft 365 |
| MAIL_PRIVATE_SERVERS | empty | Mail servers on your own network that mailboxes may be on, by host name or address as people type it, comma-separated; every other mail server must be on the internet |
| MAIL_ALLOW_PRIVATE_SERVERS | false | Let mailboxes live on private or loopback addresses: tests on one machine only |
| MAIL_GROUP_MAILBOXES | false | Show members the group mailboxes of their mail server in Mail, beside their own mailbox (Mail, "Group mailboxes"). true or false |
| MAIL_PROVISION_URL, MAIL_PROVISION_TOKEN_FILE | empty | Hearth Mail's address and an API key of an account with its administrators' role (Hearth's admins are the mail admins; a lesser key cannot manage mailboxes whose account is an administrator there): members' mailboxes are made and kept in step there, and Administration, Mailboxes runs the server's domains, mailboxes, groups and lists. Both or neither |
| INTERNAL_LISTEN, MAIL_SERVICE_KEY_FILE | empty (off) | The channel Hearth Mail calls: the IP address and port of a listener of its own (for example `172.31.187.2:8081` on a network only Hearth and the mail server join; never a name, never all interfaces, never LISTEN's or METRICS_LISTEN's, never published) that serves only `/internal/mail/`, and a file with the shared key (32 characters or more, the one Hearth Mail has as HEARTH_MAIL_HEARTH_KEY_FILE). Both or neither; served by the web role. The public address answers 404 below `/internal/` |
| MAIL_CONSOLE_URL, MAIL_CONSOLE_ACCOUNT, MAIL_CONSOLE_SIGNING_KEY_FILE | empty (off) | Hearth Mail's admin console opened from Administration with the admin's Hearth sign-in (Mail, "Hearth Mail's admin console"): the console's address (https, a host of its own, no path), the mail server administrator account it signs in as (an address), and a file with Hearth's Ed25519 private key (PEM). All three or none |
| LITELLM_URL, LITELLM_KEY_FILE | empty (off) | The LiteLLM proxy and Hearth's key, both or neither: Dictate, the Copilot and the Office assistant, the reader's read aloud, and the content index's search by meaning |
| QDRANT_URL, QDRANT_API_KEY_FILE | empty (off) | Hearth's Qdrant, both or neither: the vector store of the content index's search by meaning (files, notes, mail and the rest). The embedding model is chosen in Administration, Search index |
| OFFICE_ENGINE_KEY | empty (off) | The key the office engine presents to Hearth's assistant gateway (its aiSettings provider key), at least 32 characters; empty: no assistant |
| OFFICE_SHARED_DIR | empty | The folder shared with the Hearth Office container: Hearth writes the editor's colour themes and the extra fonts there |
| LIBRETRANSLATE_URL | empty (off) | The LibreTranslate server the reader's Look up translates phrases with, asked by Hearth server to server (live: http://libretranslate:5000 on the network site_translate); without it phrases are not translated and single words come from the dictionaries only |
| SIGNER_URL, SIGNER_SECRET_FILE | empty (off) | The profile signer (hearth-signer), both or neither: it signs the native apps' contacts and calendars profile ("Signing the contacts and calendars profile"); the secret is 32 characters or more. Without it the profile is served unsigned |
| LANGUAGETOOL_URL | empty (off) | Hearth's own LanguageTool server (deploy/languagetool), which checks spelling and grammar for the Office editor's add-in through Hearth |
| OFFICE_JWT_SECRET | empty (Hearth Office does not convert to PDF) | Hearth Office's JWT secret (the engine's JWT_SECRET, the same value), at least 32 characters: signs Convert to PDF's requests to the engine |
| PDF_ENGINE | empty (PDF tools off) | The PDF engine, hearth-pdf; the image ships /usr/local/bin/hearth-pdf |
| OCR_HELPER | empty (no text recognition) | The text recognition helper, hearth-ocr (PP-OCRv6 on ONNX Runtime): with OCR_PROVIDER=local, Recognise text and the search index's reading of scans and pictures; the image ships /usr/local/bin/hearth-ocr |
| OCR_MODELS_DIR | empty (required with OCR_HELPER) | Its models, a folder of small and tiny; the image ships /usr/local/share/hearth-ocr/models |
| OCR_WORKERS | 2 | Recognise text jobs at once, across the server (the content index's background reading has one of its own) |
| OCR_PROVIDER | local | What reads every scan and picture (the search index, Recognise text, Fill & Sign's places on scans): local (OCR_HELPER), google-vision (Google Cloud Vision, direct, with GOOGLE_VISION_API_KEY_FILE; word places kept), or mistral (Mistral OCR through LiteLLM; text only: one block a page, no places on scans). A provider missing its key or proxy stops the start; no other is ever tried |
| GOOGLE_VISION_API_KEY_FILE | empty | Google Cloud Vision's API key, required with OCR_PROVIDER=google-vision |
| OCR_THREADS | 2 | Cores one reading may use |
| OCR_TIMEOUT_SECONDS | 300 | One reading's limit |
| OCR_MEMORY_MB | 2048 | One reading's memory limit (set by hearth-jail before the helper starts); a page takes about 1 GB with small, 0.5 GB with tiny |
| OCR_TINY_MEMORY_PERCENT, OCR_TINY_CPU_PERCENT | 65, 70 | At or above either (this container's memory against its limit, its processors against its quota), pages are read by the tiny model |
| PDF_FONTS_DIR | empty (Latin, Greek and Cyrillic only) | The fonts the PDF engine draws text beyond Western European with (signatures, form values, added text, watermarks, headers and footers, redaction labels, new PDFs from text): Inter-Regular.ttf, IBMPlexSansArabic-Regular.ttf, NotoSansArabic-Regular.ttf, NotoSansHebrew-Regular.ttf, NotoSansDevanagari-Regular.ttf, NotoSansCJKsc-Regular.otf and NotoEmoji.ttf; the image ships them with Typst's in /usr/local/share/typst/fonts. A missing file is warned about at start |
| PDF_SERVER_FONTS_DIR | empty (none) | Complete fonts the PDF engine may embed when an edit needs a letter the PDF's copy of that same font lacks (matched by the exact font name, never another family); deploy/docker-compose.yml points it at the Office core fonts, /data/office/corefonts. Read only at its top level. Empty or without fonts: such letters need the person's agreement to a similar face (warned at start when set but empty) |
| PDF_WORKERS | 2 | PDF jobs at once; more wait their turn |
| PDF_TIMEOUT_SECONDS | 300 | One PDF job's limit |
| PDF_MEMORY_MB | 1536 | One PDF job's memory limit (set by hearth-jail, beside Hearth's binary, before the engine starts) |
| IMAGE_ENGINE | empty (picture tools off) | The picture engine, hearth-image; the image ships /usr/local/bin/hearth-image. Off: pictures show as the browser draws them, with no thumbnails or editing |
| IMAGE_WORKERS | 4 | Picture jobs at once (thumbnails, edits, batches); more wait their turn |
| IMAGE_THREADS | 2 | Cores one picture job may use |
| IMAGE_TIMEOUT_SECONDS | 120 | One picture job's limit |
| IMAGE_MEMORY_MB | 3072 | One picture job's memory limit (set by hearth-jail, beside Hearth's binary, before the engine starts) |
| IMAGE_MAX_MEGAPIXELS | 100 | The largest picture read, checked from its header before decoding |
| IMAGE_MAX_INPUT_MB | 256 | The largest picture file read |
| TYPST_ENGINE | empty (no export) | The typst compiler; the image ships /usr/local/bin/typst. Off: .typ files still open and preview in the browser, with no Export PDF. Every compile runs in the jail program hearth-jail, which must be beside Hearth's binary (the image ships /hearth-jail); Hearth will not start without it |
| TYPST_FONTS | empty (required with TYPST_ENGINE) | The bundled fonts; the image ships /usr/local/share/typst/fonts (typst/fonts in the repository) |
| TYPST_WORKERS | 2 | Exports at once |
| TYPST_WAIT_SECONDS | 10 | How long an export waits for one of them before it is refused as busy |
| TYPST_THREADS | 2 | Threads one export uses |
| TYPST_TIMEOUT_SECONDS | 60 | One export's time limit |
| TYPST_MEMORY_MB | 1536 | One export's memory limit |
| TYPST_MAX_INPUT_MB | 64 | A document and the files it uses, together |
| TYPST_MAX_FILES | 500 | Files one document may use |
| TYPST_MAX_OUTPUT_MB | 100 | The largest PDF an export writes |
| TYPST_PACKAGES | (none) | The folder of Hearth's mirror of Typst Universe; empty: packages off |
| TYPST_PACKAGES_URL | (none) | The package registry the mirror fetches from (https://packages.typst.org); required with TYPST_PACKAGES |
| TYPST_SHARED_FONTS | (none) | The folder of fonts for everyone an admin adds; empty: none |
| TYPST_PACKAGE_MAX_MB | 100 | The largest package archive fetched (four times that unpacked) |
| PDF_TSA_URL | empty | The timestamp authority certificate signatures use (RFC 3161); empty: no timestamps, so no long-term validation |
| FEDERATION | on | Sharing with other servers (on or off) |
| COPILOT_WEB_ALLOW_PRIVATE | false | Let the Copilot read web pages on private and loopback addresses: tests on one machine only |
| FILES_LINK_ALLOW_PRIVATE | false | Let uploads from a link reach private and loopback addresses: tests on one machine only |
| EXTERNAL_OWN_ALLOW_PRIVATE | false | Let people's own external storage and personal backup targets be on private and loopback addresses: tests on one machine only |
| NOTES_CLIP_ALLOW_PRIVATE | false | Let the web clipper fetch clipped pictures from private and loopback addresses: tests on one machine only |
| NCBI_TOOL | hearth | The program's name sent to NCBI with every PubMed request |
| NCBI_EMAIL | (none) | The deployment's contact address sent to NCBI: a generic address, not a person's |
| NCBI_API_KEY_FILE | (none) | A file holding the deployment's NCBI API key: PubMed requests at 10 a second instead of 3, for everyone who has not set a key of their own |
| CROSSREF_MAILTO | (none) | The contact address sent to Crossref for DOI lookups (its faster "polite" pool) |
| SPACES_EMBED_HOSTS | empty (embeds off) | Hosts whose pages a space's embed block may show, comma-separated (www.youtube.com); each also allows the names below it |
| FEDERATION_ALLOW_INSECURE | false | Let federation use http and private addresses: tests on one machine only |
| LOG_LEVEL | info | debug, info, warn, error |
| WEB_DIR | empty | Serve the web app from a folder instead of the built-in copy |
| MIGRATE_ON_START | true | Apply migrations when serving starts; false where a separate step runs `hearth migrate` |
| SHUTDOWN_SECONDS | 30 | On SIGTERM, how long requests in flight may take before the process exits. The stop then takes up to 28 s more on web, 26 s on jobs, 36 s for role all (internal/stopping; `hearth stop-budget --json`), so whatever stops the process must wait longer: deploy/docker-compose.yml sets it next to stop_grace_period (80 s) and refuses it from .env or the shell. Finished responses still on their way to slow readers get up to 20 s more to arrive, alongside those steps |
| SCRATCH_DIR | (system temp) | A folder on disk of this process's own for large temporary files (engines' job folders, imports, spools); emptied of Hearth's leftovers (hearth-*) at each start, and what cannot be removed is logged, never fatal. Refused when it is, holds or sits inside any data folder (STORAGE_DIR, SYNC_LINEAGE_DIR, the backup's, the caches...). Set it where /tmp is a tmpfs |
| TALK | false | true offers Talk (the app shows only then) |
| TALK_SEALED_COPY_DEFAULT | none; required with TALK=true | true or false: whether new Talk accounts keep Hearth's sealed copy of their key, so any sign-in opens their messages |
| CALLS_LIVEKIT_URL | none | Talk's calls: where browsers reach Hearth's LiveKit (wss://...); it joins the page's connect-src, and the camera and screen sharing are allowed on Hearth's pages. Empty: no calls. With it, the three below are required |
| CALLS_LIVEKIT_API_URL | none; required with CALLS_LIVEKIT_URL | where Hearth reaches LiveKit's API (http or https), to take someone out of a call |
| CALLS_LIVEKIT_KEY | none; required with CALLS_LIVEKIT_URL | the name of the API key LiveKit runs with (deploy/livekit/livekit.yaml signs its webhooks with hearth-calls) |
| CALLS_LIVEKIT_SECRET | none; required with CALLS_LIVEKIT_URL | that key's secret, at least 32 characters: it signs room tokens and LiveKit's webhooks (POST /api/v1/talk/calls/hook) |
| GIPHY_API_KEY | none | GIPHY's key for GIFs and stickers in Talk (developers.giphy.com); without it the admin switch stays off. The browser searches and loads GIPHY directly, as GIPHY requires, so the key is given to signed-in browsers and the page allows GIPHY's hosts. A beta key allows 100 calls an hour; a production key needs GIPHY's approval |
| TELEGRAM_BOT_TOKEN | none | A Telegram bot's token (from @BotFather), so people can add sticker packs from Telegram in Talk: the server reads the pack through Telegram's Bot API and keeps its own converted copy (docs/talk-stickers.md). Without it no import is offered. Used by the server only |
| TELEGRAM_API_URL | https://api.telegram.org | The Bot API server; another address only for a Bot API server of your own |
| VAULTWARDEN_URL | empty (Passwords off) | Passwords' Vaultwarden as Hearth reaches it (http://hearth-vaultwarden); set with the two below or not at all |
| VAULTWARDEN_ADMIN_TOKEN_FILE | | Its admin token in plain (Vaultwarden keeps only the hash), at least 32 characters |
| VAULTWARDEN_EMAIL_DOMAIN | | Vault sign-in names are <username>@<this>; no mail is sent to them |
| VAULTWARDEN_PUBLIC_URL | empty | Where Bitwarden's apps reach the same server (https), shown in Passwords settings; empty: through Hearth only |

## External storage

Folders from elsewhere can be mounted into Hearth. Each kind and what it
needs (internal/storage/external lists the fields for the forms):

| Kind | Needs |
| --- | --- |
| Server folder | an absolute folder inside one an admin allowed |
| S3 or compatible | endpoint, bucket, access key and secret key |
| SMB / Windows share | host, share, username and password (domain optional) |
| SFTP | host, username, a password or a private key, and the host key's SHA256 fingerprint |
| FTP / FTPS | host, username and password; TLS optional |
| WebDAV | the folder's address; username and password if it asks |
| Hearth or compatible server | the server's address, a username and an app password |
| Google Drive, OneDrive, Dropbox | an OAuth client (ID and secret), then connecting the account |

Storage a person mounts for themselves (Settings, External storage) and
the target of a personal backup must be on the internet: an address on
the server's own network (private, loopback, link-local, the shared
range a private network uses) is refused at every connection, a redirect's too.
Storage on the local network, a NAS for example, is mounted by an admin
(Administration, External storage), for everyone or for groups.

What the other side lists is not trusted: an entry named `..` or with a
slash, a backslash or a control character in its name is left out, and
a WebDAV listing is read up to 32 MB and for two minutes at most.

Any mount can be read-only. Passwords, keys and tokens are stored sealed
An admin's mount is for everyone or for chosen groups; guests never get
one. Any mount can be read-only. Passwords, keys and tokens are stored sealed
with the master key. Names with characters SMB and OneDrive refuse
(: * ? " < > |) are stored the way macOS stores them and read back as
typed.

`scripts/test-external.sh` tests every kind against a real server in a
container (SFTP, Samba, FTP, WebDAV, the reference server for the Hearth or compatible server kind, and S3 on Silo, the maintained fork of MinIO). Google Drive,
OneDrive and Dropbox are tested against fake copies of their APIs only.
`scripts/test.sh --external` starts the same servers beside the usual test
services, so the API's end-to-end test (TestMountsOnRealServers: an admin's
mount for a group and a member's own, used through Files) runs too.

## Security in the browser

The page allows scripts and styles from Hearth only (no inline script, no
eval), loads nothing from elsewhere, and requires Trusted Types with a
policies that only accept the PDF viewer's and the encryption core's own
workers: no text can become HTML or script. WebAssembly may be compiled
('wasm-unsafe-eval', which allows no eval of strings) for the encryption
core. The office engine's origin (from the Office settings) is the one
other origin the page may frame and post a form to; the microphone is
allowed for Hearth's own pages (Dictate) and that frame only. CI checks the Go and npm
dependencies for known vulnerabilities; accepted ones are listed with their
reason in scripts/vulncheck/accepted.txt.

## Commands

```
hearth serve                     migrate, then serve (the default)
hearth migrate                   only migrate
hearth openapi                   print the OpenAPI document
hearth user create --username NAME [--email E] [--display-name N] [--admin] [--guest] < password
hearth user delete --username NAME
                                 delete an account with its files, versions,
                                 previews, trash, shares and sessions (as
                                 Admin's Delete; never the last admin)
hearth mail native set --username NAME --address SERVER [--login LOGIN] < password
                                 connect a person's own Hearth Mail address as their
                                 native mailbox (safe to repeat; the password only on stdin)
hearth mail native remove --username NAME
                                 disconnect it (its mail stays on the server)
hearth mail move --to NAME [--apply] ADDRESS...
                                 give mailboxes of the mail server to one person, whoever
                                 had them, with their mail and imported passwords; without
                                 --apply it only says what would happen (safe to repeat)
hearth crypt rotate --owner home:ID|tf:ID   a new at-rest key for one account or team
                                 folder; its files, versions and trash re-encrypted
hearth crypt reseal --old-master-key-file F  move the at-rest keys to a new MASTER_KEY_FILE
hearth backup run | test | status | kit
                                 the server's backup now, its restore test now, its
                                 state, its restore kit (JSON)
hearth backup restore-key --kit F --identity F --out F [--run ID]
                                 the master key back from the backup's encrypted copy
hearth backup audit-anchors --kit F [--run ID]
                                 the audit log's day anchors kept with a run (JSON), to
                                 compare with the database's
hearth backup restore-server --kit F [--run ID] [--vaultwarden-dir D] [--skip PART,...]
                                 a whole backup into this server's empty database
                                 and file store, then new sync epochs
hearth office set --hearth-office-url URL --hearth-office-internal-url URL
      --wopi-url URL [--wopi-allow CIDR,...]
                                 Hearth Office's addresses, and Office on (the rest of
                                 the Office settings, and the switch to turn it off,
                                 are in Administration, Office)
hearth office show               Office on or off, the addresses and whether it answers
hearth copilot set --model NAME [--off] [--office]
                                 the Copilot's default model (as LiteLLM names it), the
                                 Copilot off, the Office editor's assistant on
hearth copilot show              the Copilot's switches and model
hearth index set [--on|--off] [--embed-model NAME [--min-score X]|--no-embed] [--rate-day N] [--rate-night N]
                                 the content index's settings (a flag left out keeps its
                                 value; a new model brings its calibrated least
                                 similarity unless --min-score is given); prints the
                                 index's state
hearth index show                the content index's settings, counts and queue
hearth index queue --type MIME   queues every file of a type for reading (once, when the
                                 index learns a new kind: application/epub+zip)
hearth index ocr-retry           reads again the scans and pictures whose text
                                 recognition failed (after the cause is fixed)
hearth digest preview --to ADDRESS
                                 the weekly summary for admins, sent to one address now
hearth digest show               the weekly summary's settings, recipients and next time
hearth audit export --what log|reads --from YYYY-MM-DD --to YYYY-MM-DD [--format csv|jsonl]
                                 the audit log or the audit of reads to standard output
                                 (the export is recorded in the log)
hearth audit verify [--file EXPORT.jsonl]
                                 check the audit log's hash chain in the database, or a
                                 JSON Lines export of the log on its own; exits non-zero
                                 when it does not hold
hearth sync new-epoch            every storage gets a new sync epoch: run after
                                 restoring the database by hand (the restore
                                 playbook runs it); sync clients list their
                                 folders again
hearth sync status               the sync feed's storages, markers, and files
                                 still without a content hash
hearth sync changes --user NAME --mount ID [--cursor C] [--limit N]
                                 one mount's sync feed as that person sees it
                                 (JSON; a check, e.g. after a deploy)
hearth signing unfinished        signing requests whose completion, sealed record
                                 or copies are missing (only reads)
hearth signing finish --request ID | --all
                                 do that missing work now (the job signing.finish
                                 does it by itself; this is for what it gave up on)
hearth notes reindex (--user NAME | --all)
                                 build Notes' index again from the files alone
hearth notes migrate --user NAME [--apply] [--report FILE]
                                 a person's notebooks to the current file format
                                 (links by name, order, placements and colours in
                                 the files, OneNote subpages under their pages);
                                 without --apply a dry run that only reports; run
                                 again to finish one that was stopped; every file
                                 written keeps its old content as a named version
hearth notes migrate --user NAME --undo [--run ID]
                                 put back what a migration (or all of them) wrote,
                                 where the files are still as it left them
hearth dict import SOURCE [--version V] (FILE | -)
                                 replace one of the reader's Look up dictionaries
                                 (wordnet, wiktionary-en, -es, -fr) with a file as
                                 published, gzipped or not; readers keep the old
                                 one until the new one is whole
hearth dict show                 the dictionaries imported, editions and SHA-256
hearth healthcheck               exit 0 if the server answers /healthz
hearth stop-budget --json        what a stop waits for after SHUTDOWN_SECONDS,
                                 step by step and per role (internal/stopping);
                                 the same as internal/stopping/budget.json
```

`/healthz` answers when the process runs; `/readyz` when Postgres, Valkey,
the file store and the event stream all answer.

## Tests

```
scripts/test.sh                  go vet, the sqlc check, every Go test (race detector on;
                                 TEST_NO_RACE=1 leaves it off, for speed budgets),
                                 against throwaway Postgres, Valkey, S3 (Silo) and Qdrant containers
                                 (Postgres on deploy/postgres/postgresql.conf, as live;
                                 INDEX_BENCH=1: the content search's speed budget on
                                 100 000 parts instead of 10 000; TEST_PLAN=FILE: only the
                                 tests FILE lists, "PACKAGE [RUN-REGEX]" a line, without the
                                 sqlc check and vet, as the GitHub workflow's Go shards run)
scripts/gh-test.sh [BRANCH]      the Go suite and the browser suite on GitHub's runners, in
                                 parallel shards (.github/workflows/tests.yml): exports the
                                 branch to the public build copy, starts the run, waits, and
                                 prints each job's result with the failing tests; --go PKGS,
                                 --specs SPECS, --no-go, --no-e2e, --webkit, --no-wait
scripts/fullrun/run.py STATE     the whole Go and browser suite (webkit lanes included) at a
                                 merged commit, started after each merge to main by the
                                 host's watcher (hearth-fullrun); the browser suite in batches of
                                 10-15 minutes that let other Dell browser runs go between them;
                                 the report is STATE/latest.md: counts, the failures new since the
                                 run before, the merges it covers. Those two suites run their
                                 mail tests on upstream Inbuxa (the test machine has no Hearth Mail
                                 image); the mail tests against Hearth Mail run beside them
                                 on the rented x86 test machine and are counted on their own line
scripts/export/public-mirror.sh  the public build copy of a branch (github.com/ifedan-ed/hearth):
                                 a filtered snapshot, checked for private words and model names
                                 (public-scan.py with public-deny.txt and public-allow.txt: every
                                 file, path, the branch name, the commit's identity and message),
                                 large files and secrets (gitleaks), pushed as a fast-forward
                                 only (--push); scripts/gh-test.sh runs it
scripts/export/test-export.sh    the export's own test on tiny made-up repositories: a clean
                                 tree publishes, each planted hit (a file, a folder name, a binary,
                                 the engine, the branch name, an identity, a trailer) and a broken
                                 word list refuse it
npm run docs:check (in web/)     the manual against the code: every setting in internal/config
                                 in the configuration reference with its default and nothing
                                 more, links and anchors between pages, every picture shown and
                                 present, the voice (no bold); part of npm run lint and CI
npm run public-site (in web/)    the published spaces' stylesheet and icons
                                 (internal/spaces/site/app.css, icons.json) made again from the
                                 app's own; `node scripts/public-site.mjs --check` (in the web
                                 build and npm run lint) fails when they are behind
npm run docs:site (in web/)      the manual as a static site (.work/docs-site, or a folder given):
                                 a contents column with search, breadcrumbs, a drawer on phones;
                                 its stylesheet and script in web/scripts/docs-site/; checked by
                                 e2e/docs-site.spec.ts
DESIGN_SHOTS=docs npx playwright test docs-shots --project=desktop
                                 the manual's screenshots from sample data (screenshots/docs);
                                 node scripts/docs-images.mjs copies them to docs/manual/images
scripts/dbscale/run.sh           the hot queries' p50/p95 on a filled test Postgres (README,
                                 "Database")
scripts/dbscale/probe            a migration measured before and after on a filled test
                                 Postgres, test machines only (README, "Database")
scripts/test-expand-contract.sh --base-rev REV
                                 the previous release (commit REV; main's head for a branch)
                                 against the schema this tree's migrations make: the lint over
                                 the new migrations, every SQL statement of the old source
                                 described and planned on both schemas, and the old binary
                                 started on the new schema and compared with itself on its own
                                 (docs/migrations.md); skips when no migration was added.
                                 scripts/test.sh --expand-contract ... starts its Postgres and
                                 Valkey; CI runs it on every branch and push to main
scripts/test-media.sh            previews, virus scan and mail against a real clamd and mailpit
scripts/test-federation.sh       sharing both ways with a real reference server
scripts/test-dav-clients.sh      real CalDAV/CardDAV clients (python caldav, vdirsyncer) and
                                 DAVx5's and Thunderbird's request sequences; --reference
                                 runs them against the reference server as well
scripts/test-scheduling.sh       invitations, updates, cancellations and replies by mail
                                 through a real mailpit, read back and parsed
scripts/mail-server.sh           a throwaway Hearth Mail on a throwaway PostgreSQL with three test
                                 mailboxes (test.sh starts it; NO_MAIL_SERVER=1 leaves it out): the build scripts/mail-image
                                 names, see "The tests' mail server" below. MAIL_TEST_DOVECOT=1
                                 adds a Dovecot for the browser tests of IMAP mailboxes,
                                 MAIL_TEST_QDRANT=1 a Qdrant for search by meaning,
                                 MAIL_TEST_INTERNET=cloudflare lets the server reach Cloudflare's
                                 API and nothing else (the test of a refused DNS publish),
                                 MAIL_TEST_HEARTH_URL and MAIL_TEST_HEARTH_KEY (a key file) point
                                 the server at a Hearth's internal listener (test.sh sets both, on
                                 the Docker bridge's address; the channel's proofs need
                                 MAIL_TEST_IMAGE=hearth-mail:<tag>, a build with the channel);
                                 with them the server's only resolver is a DNS stand-in that
                                 answers for example.net (SPF, DMARC) and nothing else
scripts/test-imap.sh             the IMAP connector against Dovecot, with an SMTP server in front
                                 of its LMTP (scripts/mailtest/dovecot.sh)
scripts/test-passwords.sh        Passwords against Bitwarden's own CLI: a vault Hearth's code
                                 wrote, read by `bw`, and what `bw` wrote, read by Hearth's code
                                 (a throwaway Vaultwarden with TLS; test.sh starts one without)
scripts/test-crypt.sh            the Rust crypto core: tests, test vectors, clippy, the
                                 UniFFI bindings check
scripts/build-crypt.sh           the core as WebAssembly into web/src/crypt/pkg (needed
                                 before building the web app)
scripts/build-pdf-engine.sh      the PDF engine into pdf/bin, at the engine commit in
                                 pdf/ENGINE_REV from the engine's checkout
                                 (PDF_ENGINE_CHECKOUT, default /srv/
                                 hearth-pdfcraft); test.sh and the browser tests use it
                                 when it is there (otherwise the PDF tests skip)
scripts/build-pdf-text.sh        the PDF engine's text model (pdf/text) as WebAssembly into
                                 web/src/screens/pdf/textedit/pkg (needed before building
                                 the web app); its own tests: cargo test -p hearth-pdf-text
                                 inside the engine's workspace (pdf/text/Cargo.toml)
scripts/build-image-engine.sh    the picture engine into imageops/bin; test.sh and the
                                 browser tests use it when it is there (otherwise the
                                 picture tests skip)
scripts/test-image-engine.sh     the picture engine's own Rust tests (sizes, fit and fill,
                                 colour conversion, size limits), in the Dockerfile's
                                 imageops-test stage
scripts/fetch-typst.sh           the typst compiler (the Dockerfile's version, its checksum
                                 checked) into typst/bin; test.sh and the browser tests use
                                 it when it is there (otherwise the Typst tests skip)
node web/scripts/typst-fonts.mjs after adding or changing a font in typst/fonts (and its
                                 SHA256SUMS): the preview's font list
node web/scripts/mail-render-check.mjs <message.eml> <folder>
                                 a sent message drawn by Chromium, WebKit and Gecko and as
                                 Gmail serves it, with its HTML checked against Outlook's
                                 and Gmail's rules (mail-compose.spec saves sent.eml)
ARCHIVE_TEST_7Z=<7z>             7-Zip itself extracts a zip Hearth encrypted
                                 (internal/archive TestSevenZipOpensOurs; skipped without
                                 7z); internal/archive/testdata/make.sh remakes the fixtures
scripts/build-onenote.sh         the OneNote reader (onenote/) into
                                 internal/notes/importer/onenote/wasm; the Go build embeds it
                                 (without it the OneNote tests skip and the server says it
                                 cannot read OneNote's files)
scripts/office-engines.sh up     a throwaway Hearth Office: Office's browser tests
                                 and Convert to PDF (pdf.spec, details-pane.spec,
                                 TestConvertToPDFRealEngine with TEST_OFFICE_*)
scripts/pyhanko/build.sh         pyHanko, the independent checker of signed PDFs in the tests
scripts/test-pdf-fidelity.sh     every PDF edit on a corpus of public PDFs, each result compared
                                 with the original (pixels outside the edit, fonts, text, structure,
                                 signatures); --quick, --file, --op; report in .work/fidelity.
                                 scripts/pdftools/build.sh builds its qpdf/poppler image; test.sh
                                 runs the quick part when the engine and that image are there
scripts/export-quality/run.sh    PDF-to-Word export scored per file (text, order, paragraphs,
                                 headings, lists, tables, fonts, pictures) on generated letters,
                                 reports, articles and slides plus the fidelity corpus;
                                 table.py compares two engines' scores
scripts/test-officegen-engine.sh the presentations made from Markdown opened in Hearth Office's own
                                 converter (x2t, from the pinned image): every slide must become a
                                 PDF page; files in .work/officegen-engine
scripts/test-pdf-detect.sh       the detection of places to sign or fill on a corpus of public forms
                                 with hand-made labels: precision and recall per kind against the
                                 recorded floors, time a page; report in .work/detect (the ordinary
                                 Go run checks the three committed forms)
scripts/test-slides.sh           presentations Hearth draws (internal/slides): every theme times every
                                 kind, the longest texts the layout allows and other scripts, drawn by
                                 LibreOffice and by Hearth Office's converter in throwaway containers,
                                 every word held to its box; the files and PDFs kept in .work/slides-check
scripts/test-reports.sh          reports Hearth writes (internal/reports): the corpus as .docx drawn by
                                 the same two programs, every word inside the page's margins and every
                                 table word whole; kept in .work/reports-check
scripts/test-typst-docs.sh       every example of typst's documentation (725, at the version Hearth
                                 runs) compiled by typst itself, by the export (in the jail) and by
                                 the preview's compiler, then compared page by page; understood
                                 differences in scripts/typst-docs/known.json with their reason
scripts/test-signing-legal.sh    signed PDFs at every level checked by pyHanko and the EU's DSS
                                 validator, and every signing certificate's audit trail, in
                                 containers without network; reports in docs/signing-legal-reports
scripts/test-external.sh         the external storage backends against real SFTP, SMB, FTP,
                                 WebDAV, reference and S3 servers (NO_REFERENCE_SERVER=1 skips
                                 the reference server); scripts/test.sh --external adds
                                 the same servers to a whole run (scripts/lib/external-servers.sh)
scripts/test-backup.sh           the backups against real Postgres, Valkey, S3 (Silo), SFTP and WebDAV:
                                 whole-server, person and folder restores compared by checksum and
                                 row counts, the restore test, personal backups plain and age-
                                 encrypted (opened with the age program), resume, permissions
scripts/test-backup-restore.sh   the built image backs up a throwaway stack and restores it whole
                                 into a second one with the restore commands; files and tables compared
scripts/fetch-restic.sh          restic at the image's version into .work/bin (the tests use it)
scripts/wopi-validator.sh        Microsoft's WOPI validator against a test Hearth
scripts/signin-collage.sh        the sign-in page's collage made again from the app's own screens
                                 (sample data, a throwaway server); run when npm test says it is stale
scripts/sync-proof.sh            the desktop sync client syncing a folder to a running
                                 Hearth and back, compared by checksum
E2E_CALLS=1 npx playwright test talk-calls
                                 Talk's calls through a real LiveKit (the deploy's binary, taken
                                 out of deploy/livekit's image by scripts/fetch-livekit.sh) on free
                                 ports: two people in an encrypted video call at desktop and phone
                                 size with the browsers' fake camera and microphone, pictures and
                                 sound decoded both ways, an outsider without the key decoding no
                                 frame, and Chromium with Firefox
E2E_PDF_TSA=1 npx playwright test signing
                                 the signing browser tests with a throwaway timestamp authority
                                 (scripts/tsa, on a free port the test server starts it on)
cd web && npm test               the web app's unit tests
cd web && npm run compat         the built app against the browser targets (also the end of
                                 `npm run build`): a built-in newer than Safari 18, Chrome 109
                                 or Firefox ESR 128 fails it unless web/src/lib/compat fills it
                                 in first (`-- --list` prints every use and why it passes)
E2E_OLD_ENGINE=1 npx playwright test --project old-desktop --project old-phone --project old-iphone
                                 the PDF workspace's, the reader's and the PDF editor's specs with
                                 those built-ins taken away in the page and in pdf.js's worker
                                 (without the switch, every run walks the reader and the workspace so)
E2E_OLD_CHROMIUM=$(scripts/fetch-old-chromium.sh) npx playwright test --project chrome-109 --project chrome-109-phone
                                 the same on a real Chromium 109 (fetched and checked into .work)
GOTOOLCHAIN=go1.27.4 go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 -format json ./... | go run ./scripts/vulncheck
                                 known vulnerabilities the code reaches (fails on a scan that
                                 did not load the code, as when built with an older Go)
eval "$(E2E_PORT=18930 scripts/test.sh --keep)"  # throwaway services for the browser tests, then:
cd web && E2E_PORT=18930 npx playwright test    every screen at desktop and phone width
                                 (one E2E_PORT for both: the test mail server registers
                                 that port's sign-in callback)
```

### The tests' mail server

The mail tests run against Hearth Mail, in a throwaway container with no
internet, on 127.0.0.1 only: scripts/mail-server.sh, which scripts/test.sh
starts.

- The image is the Hearth Mail build named in scripts/mail-image
  (`hearth-mail:<a Hearth Mail commit>`). That file is the one place that
  names it; change it when Hearth Mail's main moves.
- Hearth's address as the server sees it (the Docker bridge's gateway)
  is an allowed address there (`x:AllowedIp`), as Hearth's container is
  on a live server, so Hearth's retries for mailboxes removed on the
  server never block it. Each account's sign-in waits still apply. A
  Hearth Mail build that refuses it stops the script.
- The server keeps everything in a throwaway PostgreSQL 16 started beside
  it (data in memory, removed with the server), the store Hearth Mail
  supports. Starting, setting up and filling it takes about 7 seconds
  (6.6 s on the x86 test machine; the script prints the time).
- The channel's proofs (TestMailChannelEndToEnd,
  TestMailAppPasswordEndToEnd, about five minutes together) run in every
  run against a Hearth Mail build and are skipped against other servers.
- Hearth Mail's images are in no registry. Build the image with Hearth
  Mail's `ci/build-image.sh` in a checkout of Hearth Mail at that commit
  (its docs/building.md; it tags `hearth-mail:<12 characters>`), and load
  it on the machine that runs the tests if that is another one
  (`docker save` there, `docker load` here).
- When the image is not on the machine, or is not labelled a Hearth Mail
  build, the script stops and names the image and the recipe. It never
  starts another server instead. scripts/test.sh checks this first
  (`scripts/mail-server.sh --check`), before it starts any service.
- `MAIL_TEST_IMAGE=<image>` runs another server on purpose: another Hearth
  Mail build, the Inbuxa release Hearth Mail was forked from
  (scripts/mail-image-upstream) or Stalwart. Such a run shows that other
  JMAP servers still work; it proves nothing about Hearth Mail. The
  GitHub workflow's runs are of this kind (no runner has a Hearth Mail
  image) and their job names say so.
- Against a Hearth Mail build no mail test skips for a missing setting:
  it fails instead (MAIL_TEST_HEARTH_MAIL, which the script sets). Tests
  behind a switch of their own (MAIL_TEST_DOVECOT, MAIL_TEST_QDRANT,
  MAIL_TEST_INTERNET) still skip without the switch.
- `MAIL_TEST_INTERNET=cloudflare` is for one test: a DNS provider that
  refuses a publish (TestMailAdminDNSFailed, web/e2e/mail-dns.spec.ts).
  The server is let through to api.cloudflare.com only, and is given a
  made-up token and a made-up name under `.test`. Nothing real is asked
  for or published. Off by default.
- web/e2e/mail-dns-real.spec.ts publishes a domain's records through a
  real provider account and checks them in public DNS. It skips unless
  prepared by hand: a git-ignored web/e2e/mail-dns-real.domain with the
  mail domain (one name under the zone, three labels or more, never a
  name that is a zone itself), and `MAIL_TEST_DNS_TOKEN_FILE` naming a file with a token
  for that zone. Run it alone, desktop then phone, with one worker. It
  removes the provider account (and so the token) from the throwaway
  server when it ends, passed or not. The mail server leaves the
  published records in the zone; the test prints their names for
  removal.

scripts/test-clients.sh runs litmus (the WebDAV test suite) and the
desktop sync client's command-line engine against a throwaway
Hearth, syncing generated files both ways and comparing checksums.

web/e2e/README.md lists every build, service and switch a complete local
run needs, so no browser test skips for a missing part.

The browser tests start their own server (scripts/e2e-server.sh) and save a
screenshot of every screen to web/screenshots/. The server listens on
`E2E_PORT` (18930 unless set; give each checkout its own when several run
at once) and keeps its folder (the binary, a master key, uploaded files)
in .work/e2e in the checkout, or in `E2E_WORK_ROOT`; folders left by
killed servers are removed at the next start. CI runs all of it on every
push (.forgejo/workflows/ci.yml).

Dictate's tests: the Go tests use a stand-in transcription server;
`DICTATE_LITELLM_URL`, `DICTATE_LITELLM_KEY_FILE` and
`DICTATE_LITELLM_MODEL` add one real call through LiteLLM with a recorded
sentence (web/e2e/fixtures/dictate.wav). The browser tests play that
sentence through Chromium's fake microphone and need
`E2E_LITELLM_KEY_FILE` (and `E2E_LITELLM_URL` when LiteLLM is not on
127.0.0.1:4000); they print each delay from the end of speech to the final
words.

The Timeline's tests use made-up pictures and videos only
(internal/photos/meta/metatest; `go run ./scripts/photogen samples DIR N`
writes a set). Its speed budgets are held in the Go suite
(TestPhotosTimelineBudgets: the spine and a window of a 100,000-photo
library; `PHOTOS_SPEED=1` adds the database's size and the pipeline's
throughput; BenchmarkTimelineSpine and BenchmarkTimelineWindow for
`go test -bench`). The browser's scroll test of a 100,000-photo library
runs with `E2E_PHOTOS_COUNT=100000 npx playwright test e2e/photos-bench.spec.ts`
before a Timeline merge (a heavy run: through loadwait). The Timeline's
and Immich's browser tests (web/e2e/files-timeline.spec.ts) run on an
iPhone (WebKit) as well as at desktop and phone width; Immich's run
against a stand-in with a made-up library (scripts/standin-immich, started
by scripts/e2e-server.sh).

The reader's browser tests (web/e2e/reader.spec.ts) read aloud through
the real LiteLLM with `E2E_LITELLM_KEY_FILE` (skipped without), and with
`E2E_READER_SAMPLES` (a folder holding thinkpython2.pdf and
moby-dick.epub) time a 244-page PDF and a whole novel. The Go test
TestSampleBooks opens real books from `READER_SAMPLES` the same way.
web/e2e/reader-aloud.spec.ts (the stand-in model, also on an iPhone in
WebKit) checks the column order, tapping to read and the voice list. The
reading order is measured on real PDFs with `READER_ORDER_SAMPLES=<folder>
npx vitest run order.corpus --silent=false` (against poppler's
pdftotext), and the voice lists against the real LiteLLM with
`READER_LIVE_LITELLM_URL` and `READER_LIVE_LITELLM_KEY_FILE` (go test
./internal/reader -run TestCatalogueLive; it speaks a word in every
voice).

Notes' tests: internal/notes/doc checks that every kind of block and
mark survives Markdown and back unchanged; internal/notes/importer reads
real exports in its testdata (a Joplin .jex and Markdown export made by
Joplin's own terminal app, Evernote .enex files from evernote2md's tests,
a Markdown notes folder, a OneNote-style .mht, and public OneNote files:
a notebook package, a real OneNote export, OneDrive downloads and
Microsoft's protocol test sections, listed in testdata/onenote/NOTICE);
internal/notes/importer/onenote feeds the OneNote reader cut, randomly
damaged and oversized files and holds it to its memory, time and output
caps; internal/httpapi/notes_test.go
calls every Notes operation as the owner, as readers and editors of a
shared notebook and as a stranger, and imports each sample through the
API. web/e2e/notes.spec.ts draws ink with a pen's pointer events
(web/e2e/notes-ink.spec.ts: palm rejection, the erasers, the lasso, undo
and a 2,000-stroke drawing, also on the iPhone),
sketches in Excalidraw, co-edits as two people, clips with the
bookmarklet and imports, at both widths; web/e2e/notes-onenote.spec.ts
imports OneNote notebooks, sections and OneDrive downloads in the browser
and opens the pages.

The Copilot's tests: the Go tests (internal/httpapi/copilot_test.go,
copilot_chat_test.go, copilot_tools_test.go, copilot_actions_test.go,
which sends mail only through the throwaway mail server and checks that
nothing changes before a Confirm, and copilot_s6b_test.go, the same for
calendars, tasks, contacts, notes and PDFs, the PDF part with the engine), internal/copilot and its
tool packages, and internal/db's TestCopilotChatMigration, which takes
generated chats through the chat-tree migration and back) run
against a stand-in model (internal/llm/llmtest) whose answers follow fixed
rules, including the permission tests (what the Copilot may not see) and
the checks every tool's declaration must pass;
`COPILOT_LITELLM_URL`, `COPILOT_LITELLM_KEY_FILE` and `COPILOT_MODEL` add
a real turn through LiteLLM that prints the time to the first word. The
browser tests (web/e2e/copilot.spec.ts, and copilot-chat.spec.ts for
every control of the chat, also on the iPhone project) need `E2E_COPILOT_STANDIN=1` (the
stand-in, scripts/standin-llm) or `E2E_LITELLM_KEY_FILE` with
`E2E_COPILOT_MODEL` (a real model; the timings printed are then real).

The Copilot's speed budgets (docs/copilot-v2.md, C7) are tests that
fail: internal/copilot/bench_test.go holds Hearth's own share of the
first token under 60 ms, the statements run before the model call and
the allocations per turn (`scripts/test.sh -run '^$' -bench
TurnOverhead -benchmem ./internal/copilot` prints the figures);
web/e2e/copilot-speed.spec.ts (with `E2E_COPILOT_STANDIN=1`) holds the
panel's opening, the first word on screen and a 500-message chat's
opening to their budgets, and in that chat holds typing to the composer
alone (no other redraw, under a frame of work per key) and a streamed
answer to its own turn; `npm run size -- --check` in web/ holds the
first page and the Copilot's chunks under web/size-budget.json (the
image build runs it too, so a build over a ceiling fails).
scripts/copilot-live-check.sh measures the first word on the live server
with a temporary account (five questions, median under 1.5 s) and
deletes the account; `--presentations` adds three presentations and
`--documents` a report and an infographic, each timed from the send.

Notes' speed budgets (docs/notes-v2.md, B6) are tests too:
internal/notes/bench_test.go (`scripts/test.sh -run TestNotesBudgets -v
./internal/notes`; the converter, opening and saving pages, statements
per call; `HEARTH_NOTES_BIG=1` adds the 10,000-page notebook: section
lists, search, rebuilding the index), web/e2e/notes-speed.spec.ts (a page
opening, typing measured as the browser's own work per key, a 5,000-block
page, another person's keystroke, typing to the file written;
`NOTES_BENCH_BIG=1` adds the 10,000-page notebook) and Notes' rows in
web/size-budget.json. web/e2e/notes-a11y.spec.ts audits every Notes
screen with axe-core and walks it with the Tab key. A budget missed today
is printed as a known failure with its figure and held to it.

Notes' file format is proven by internal/notes/doc's tests: the
specification's cases (docs/notes-syntax/vectors, also read by the
editor in web/src/screens/notes/syntax.test.ts), a corpus of awkward
files (docs/notes-syntax/corpus), and every generated page, each read
and saved unedited (the same bytes) and edited, block by block and item
by item (only that block's bytes change); `go test -fuzz FuzzRead
./internal/notes/doc` fuzzes the reader. internal/notes's
TestReindexEqualsIndex, TestMigrate and TestMigrateResumes prove the
index and the migration; web/e2e/notes-model.spec.ts does the same
through the editor.

The notebooks these tests use come from scripts/notes-gen: generated
content only, the same bytes for the same seed.

    go run ./scripts/notes-gen hash -preset standard -seed 1
    go run ./scripts/notes-gen files -preset all -seed 1 -out DIR
    go run ./scripts/notes-gen load -preset long -seed 1 -url http://localhost:18930 -user NAME < password-file

Presets: standard (three notebooks with every block kind, link shape,
placement, colour, order, OneNote subpage level, awkward name and file
shape other tools write), long (pages of 50, 300 and 5,000 blocks), big
(a notebook of 10,000 pages) and all; `-long`, `-pages` and `-sections`
change the numbers, and `-salt` changes only the pages' ids (page ids
are unique per server, so each account loaded gets its own). `files` writes the notebooks as they sit in Files
plus notes-gen.json (what the files do not hold today, and how to make
them again); `load` puts them into a test Hearth (localhost only).

Tables' speed is measured on generated tables from scripts/tables-gen:
twenty columns of every common kind, the same bytes for the same seed
(`go run ./scripts/tables-gen -seed 1 -rows 50000` prints their digest).
`TABLES_SCALE=1 go test -run TestTablesScale ./internal/httpapi/` loads
50,000 and then 200,000 rows into a test database and prints the
engine's times (`TABLES_EXPLAIN=1` adds the plans). TestTablesBudgets
holds a 50,000-row table to its budgets through the API; the race
detector makes every request several times slower, so the budgets are
held only without it: `TEST_NO_RACE=1 scripts/test.sh -run
TestTablesBudgets ./internal/httpapi`, or on the test machine with
`RUNNER_NO_RACE=1 the test runner go-test <worktree> ./internal/httpapi -run
TestTablesBudgets -v`. web/e2e/tables.spec.ts measures the grid's
scrolling over 50,000 rows (main-thread time per frame, and the cells in
the page).

Talk's tests: `go test -run TestTalk ./internal/talk/ ./internal/httpapi/`
covers keys and the sealed copy, an admin reset, rooms and members, one
order under two senders, tampering, presence, and a scan of every table
and of Valkey for a sent message's text (none may hold it).
`TALK_SCALE=1` runs TestTalkSpeedBudgets in a room of 1,000,000 messages
(a page of 50 and a send each under 30 ms at p95). scripts/test-crypt.sh
holds the crypto core to crypt/vectors/talk.json, which the Go tests read
too; web/e2e/talk.spec.ts runs on desktop, phone and iPhone (WebKit).

The Copilot's evaluation (docs/bench/copilot-eval): a generated corpus of
1 589 documents and 130 fixed questions. `scripts/eval-copilot.sh` loads
it into a throwaway Hearth and scores an arm (`--arm 1` to `5`,
`--reranker`, `--answers` for the real model with `EVAL_MODEL` and
`EVAL_LITELLM_KEY_FILE`, `--slice 200 --check` for the CI slice);
`go run ./scripts/copilot-eval report FILE...` prints and compares runs.
`scripts/eval-copilot.sh --arm 6 --answers --hard --label L` asks the hard
cases instead (an answer that is nowhere, one spread over mail and the
calendar, a very long reply thread, a question naming no place), their
few made-up messages and events added to the corpus.
`scripts/eval-copilot-general.sh LABEL` asks the general-questions set on
live with a temporary account (`MODELS=all`, the default, runs every chat
model the admins allow): 40 general questions with nothing, a folder, a
PDF or an Office document open, 21 about the account's files, 18 that need
the web, PubMed or neither, and 6 about the date; `scripts/eval-copilot.sh
--general` runs it on a throwaway server. `go run ./scripts/copilot-eval
general-report [-asked TIME] [-skip WORD] FILE...` scores saved runs
again, one line per model (questions whose model call failed are counted
apart).
Arms 2 to 5 search the content index: its embeddings come from the real
LiteLLM's `EVAL_EMBED_MODEL` (an embedding model's LiteLLM name) when
`EVAL_LITELLM_KEY_FILE` is given, else from the stand-in's word-hash
vectors (free and repeatable; the CI slice runs arm 3 so). `go run
./scripts/copilot-eval lexbench -db URL -qdrant URL -qdrant-key K`
compares the word finders (Postgres's full text ranked several ways,
Qdrant's BM25) on the corpus. `go run ./scripts/copilot-eval cutoffbench
-model M -key-file F` calibrates an embedding model's least similarity
for search by meaning on the corpus (recall at 10 at every cutoff, and
how many off-corpus queries still match). `INDEX_BENCH=1 go test
./internal/index -run TestTenant` measures search across 200 accounts
and 100 000 parts with shares between them (needs TEST_DATABASE_URL and
TEST_QDRANT_URL).

Typst's tests need the compiler (scripts/fetch-typst.sh): the Go
suite's hostile cases (`go test ./internal/typst ./internal/confined`:
reads outside the folder, the network, packages, an endless loop, a huge
allocation, input, file, output and slot limits, the jail's own probe;
the tests build the jail program, cmd/hearth-jail, themselves) and the
font choice (the fonts a signing record's text needs give the same PDF
as all of them), and export budgets (1, 20 and 200 pages), the API tests
(internal/httpapi/documents_test.go: as the person, shared folders,
traversal), web/e2e/typst.spec.ts (templates, editing, errors, export,
the folder rule in the browser, public links, the preview against the
exported PDF, Markdown's PDF before and after; desktop, phone and the
iPhone in WebKit) and web/e2e/typst-speed.spec.ts (opening cold and warm,
a key to the page redrawn, what typing renders). `npm run size -- --check`
holds the Typst chunks too. The signing tests need it as well as the PDF
engine: the records' hostile names and PDF/A (`go test
./internal/signing -run Typst`) and the API's
(internal/httpapi/signing_typst_test.go: names in every script and in
Typst syntax, and a record finished by its job after Typst was away).

Office's browser tests (web/e2e/office.spec.ts) run against the real
engine: `scripts/office-engines.sh up` starts Hearth Office (the pinned
image) in a throwaway container named for E2E_PORT, on free ports, and
prints the settings to export (E2E_OFFICE_DIR names a work folder); the
test server is reached by it through scripts/tcprelay. With
`E2E_LITELLM_KEY_FILE` the assistant answers through the real LiteLLM.
`scripts/office-engines.sh down` removes it. Without the engine those
tests are skipped.

The weekly summary's tests (internal/digest) check every figure and
every attention check against a real Postgres and real TLS and HTTP
servers, including that a healthy server gets no attention items. With
`DOVECOT_SMTP` and `DOVECOT_IMAP` (scripts/mailtest/dovecot.sh) one
summary is sent through Hearth's mailer and read back over IMAP;
`DIGEST_MAIL_OUT` names a folder for the received message and its HTML.
The browser test (web/e2e/digest.spec.ts) sends a real preview when
`E2E_SMTP` names that Dovecot's SMTP address.

The virus scan: the files tests (internal/files) run against a
switchable clamd (internal/scan/scantest), a stand-in that counts the
scans it is asked for, or the same in front of a real clamd when
`TEST_CLAMAV_ADDRESS` is set: files usable at once, findings warned of
(Delete, Ignore), disguised and polyglot files, the media and size skips, the
verdict memory (no scan for a known content), rescans under newer
signatures, the scanner away, a restart with checks waiting, the modes
switched at run time, and in strict mode an upload waiting out a short
absence and refused after a long one. internal/httpapi
TestScanAccessMatrix checks that every route serves a file awaiting its
check, and a file with a finding, to everyone who may read it. The browser test
(web/e2e/scanner.spec.ts) needs `E2E_CLAMD=1`: the test server then
scans through scripts/clamd-standin on a free port, which the test stops
and starts through a second one, and checks the admins' notice comes and
goes.

web/qa is a click-through walkthrough of every screen, menu and dialog at
both widths, against a running Hearth (local or live with a test account),
with checks for cut-off fields, overflow, contrast and Escape; how to run
it and the last checklist are in docs/qa/walkthrough.md.

### Checking mail clients

`go run ./scripts/mail-client-check --address <mailbox> --password-file <file> --dav https://<hearth>`
signs in with one Mail app password as Thunderbird does at setup (autoconfig, then IMAP and SMTP,
sending one message to the mailbox itself) and as phones do (Autodiscover, ActiveSync FolderSync and
Sync, JMAP Email/query), then opens the person's calendars and address books on Hearth's CalDAV and
CardDAV; it prints one line per check and exits 1 when one fails. `--connect 993=HOST:PORT[/starttls],...`,
`--http` and `--insecure` point it at a throwaway server; TestMailClientCheck runs it against one
in every test run against Hearth Mail. ActiveSync's calendars and contacts are reported as skipped
unless the mail server's bridge to Hearth is set (`--require-bridge` makes that a failure).

## Archives

Compress and Extract are in Files' row menu and selection bar, on a
computer and a phone. Both run in the background (the jobs process, two
at a time across the server); the transfers panel shows how far each is
and has Cancel. An extraction that is cancelled or fails takes away what
it had made.

- Compress: the items chosen in one folder become "Name.zip" beside them
  (the name can be changed; a taken name gets a number). Compression
  Normal or None. A password encrypts every file with AES-256 (the
  WinZip AE-2 format), which 7-Zip, WinZip, WinRAR, Keka, bsdtar and the
  Windows 11 23H2 Explorer and later open. Windows Explorer before
  Windows 11 23H2, and macOS Archive Utility, cannot open AES zips: use
  7-Zip or Keka there. Folder names in a zip are never encrypted.
- Extract: zip (plain, ZipCrypto and AES), tar, tar.gz, tar.bz2, tar.xz
  and RAR (versions 1.5 to 7, one volume). "Extract to" makes a folder
  named after the archive; "Extract here" puts its items beside it, each
  taken name numbered. The password is asked for when the archive is
  encrypted, and a wrong one is said at once. 7z is not read (see
  docs/decisions.md, "Archives in Files").
- Contents: an archive's items in its details pane without extracting
  it (a zip's directory; a stream format's first 5,000 items or 3
  seconds of reading). Select some, then Extract.
- Safety: a name that climbs out of the folder (.., an absolute path, a
  drive letter) and links are listed and never extracted. One extraction
  makes at most 10 GB, 100,000 files and folders, and grows by at most
  200 times (judged past 10 MB), in Administration, Archives. Decoders'
  memory is capped (256 MB of dictionary). The quota is checked before
  (a zip's or RAR's sizes) and as each file lands; extracted files are
  scanned and indexed as uploads are. Not in end-to-end folders, and an
  encrypted archive's contents are never read without its password.

## Virus scan

Uploads are scanned by clamd (ClamAV), in one of three modes chosen in
Administration, Virus scan:

- In the background (the default): an upload is accepted and usable by
  everyone at once, and checked within seconds by a background job.
  Nothing is held back while it waits. If the check finds a virus, the
  file stays where it is and readable; its owner and the admins are
  notified, and the file is marked "Virus found" in Files for everyone
  who sees it.
- Before accepting: the upload is answered only after its verdict, and an
  infected one is refused.
- Off: nothing is scanned.

In every mode pictures, videos and sound recognised by their content
(not their name), files larger than "Largest file to scan" (100 MB by
default) and contents scanned before (copies, re-uploads, restored
versions) are not sent to clamd.

Administration, Virus scan lists the viruses found, with Delete (the file
goes to the trash, restorable as any deleted file, and still marked
there) and Ignore (a false alarm: the mark goes, and the same finding in
the same file is not reported again). A file's owner can delete it from
the file's details. When clamd's signatures
update, contents seen in the last week are scanned again at once,
everything else on a rolling monthly schedule, at low priority.

## Logging and metrics

Hearth writes JSON lines to stdout; Alloy ships every Hearth container's
output to Loki (labels app="hearth", container, level), and Prometheus
scrapes /metrics on METRICS_LISTEN (:9090, never public) of both
processes, hearth (web) and hearth-jobs. The Grafana dashboard "Hearth"
(folder Hearth at logs.example) and its alert rules are generated in
the monitoring repository (grafana/generators/hearth_dashboard.py,
hearth_alerts.py).

- One line per request: `{"msg":"request","method","route","status",
  "ms","bytes","rid","user"}`. The route is the mux's template
  (`/api/v1/files/{id}`), never the path or the query; user is the
  account's id. Health checks are left out.
- Every request has an id, sent back as X-Request-Id; every line logged
  with the request's context carries it as rid, so a "request failed"
  line (the error and its cause) is found from the request line or from a
  person's report.
- One line per job: `{"msg":"job done","kind","lane","job","ms",
  "result"}`; retries (WARN) and failures (ERROR) with the error. One per
  Copilot answer: `{"msg":"copilot: run","run","state","ms","first_ms",
  "steps","tokens_in","tokens_out"}`.
- Nothing personal in clear: file and folder names, paths, logins, mail
  addresses, subjects, searches and texts become a pseudonym (`~` and 8
  hex digits, the same within one process's lines), tokens and secrets
  `[redacted]`, and errors lose addresses, tokens and queries
  (internal/observe/scrub.go; decisions.md, "Logs without personal
  content"). Postgres logs no values either (deploy/postgres/postgresql.conf).
- LOG_LEVEL sets the level (info by default; debug lines cost nothing at
  info). A line is one write to stdout; the request path's added cost is
  measured in docs/performance.md, "Logging and metrics".
- Metrics: hearth_http_requests_total and hearth_http_request_seconds by
  route, method and status; hearth_jobs_total and hearth_job_seconds by
  kind and result, hearth_job_lateness_seconds; the lanes
  (hearth_job_lane_jobs by state, hearth_job_lane_due,
  hearth_job_lane_oldest_due_seconds, hearth_job_lane_held; from the jobs
  process only, read at most every 10 s); hearth_copilot_runs_total,
  hearth_copilot_first_word_seconds, hearth_copilot_run_seconds and the
  tools'; the database pool (hearth_db_pool_connections by state,
  _acquires_total, _waits_total, _wait_seconds_total); live event streams,
  the virus scanner, sign-ins and the Go runtime. Postgres and Valkey are
  read by exporters in the monitoring repository.
- Errors also go to GlitchTip when ERROR_REPORTS_SERVER_DSN is set, with
  the same scrubbing.

## Database

Hearth's own Postgres 18 (hearth-postgres in deploy/docker-compose.yml)
runs with the settings in deploy/postgres/postgresql.conf, sized for this
server: 512 MB of shared buffers in a 2 GB container, 50 connections,
16 MB per sort or hash, SSD costs, JIT off, lz4-compressed WAL, autovacuum
sooner than the defaults. The reasons and measurements are in
docs/decisions.md ("Postgres settings, indexes and pgbouncer") and
docs/performance.md ("The database at scale").

- Changing a setting: edit that file (or the service in the compose
  file), merge, then `ansible-playbook deploy.yml -e apps=hearth -e
  parts=database` in ops-ansible. It checks the file with a throwaway
  Postgres and reloads Postgres (no connection ends). Only when a
  setting needs a restart (shared_buffers, max_connections,
  shared_preload_libraries, ...) or the service changed, it dumps the
  database to /var/lib/app-deploy/hearth/dumps (database-*.dump, three
  kept) and recreates Postgres (a few seconds in which Hearth answers 503
  and then reconnects). Then it checks that no setting waits for a
  restart and that /readyz answers. Other deploys never touch Postgres;
  a plain `deploy.yml -e apps=hearth` says when the settings differ.
- What is slow: pg_stat_statements is loaded.
  `docker exec hearth-postgres psql -U hearth -d hearth -c "SELECT
  calls, round(mean_exec_time::numeric, 2) AS ms, left(query, 120) FROM
  pg_stat_statements ORDER BY total_exec_time DESC LIMIT 20"`. Statements
  over 250 ms are in Postgres's log with their text, and over 500 ms with
  their plan (auto_explain); lock waits and temporary files too
  (`docker logs hearth-postgres`). Never their arguments, and no error's
  DETAIL: those can hold a file's name or a document's text.
- Queries: paths are in the "C" collation; "a folder and everything in
  it" is `starts_with(path, folder || '/')`, which the unique index on
  (storage_key, path) finds as a range. A foreign key gets an index on
  its column (a test fails for one without). A query that runs on every
  request is checked with EXPLAIN (ANALYZE, BUFFERS) on the scale test
  below (AGENTS.md).
- The scale test: scripts/dbscale fills a throwaway Postgres with 200
  accounts and 100,000 files (shares, activity, jobs, Notes, the content
  index), then times the hot queries with pgbench:
  `scripts/dbscale/run.sh CONTAINER fill`, then
  `scripts/dbscale/run.sh CONTAINER 10 16` (ten seconds each, sixteen
  clients) or `... explain QUERY`. scripts/photogen adds a photo library;
  scripts/dbscale/blocks.sql (piped into the container's psql) adds
  block transfer's chunk lists for the queries block_sources,
  block_sources_in and uncut_files.
- Measuring a migration: scripts/dbscale/probe stops the schema at the
  migration before a change, fills it, measures, runs the migrations
  (timing each, which is how long its locks are held at that size) and
  measures again. On a test machine only:
  `x86run go-test WORKTREE ./scripts/dbscale/probe -tags dbprobe -run
  TestProbe -v -timeout 60m`.
- No pgbouncer: Hearth holds session advisory locks and LISTENs on
  connections of its own, which transaction pooling would break, and
  session pooling would save nothing over pgx's pool (decisions.md).
- Migrations: numbered goose files in internal/db/migrations, carried in
  the binary. Each keeps the previous release working, because a rolling
  deploy and the Kubernetes Job migrate while it still serves: whatever
  takes something away (a dropped or renamed column, a type change, a new
  NOT NULL or constraint) waits for a later release than the one that
  stopped using it ("expand and contract", docs/migrations.md, with the
  recipe for each kind and how a deliberate exception is declared).
  scripts/test-expand-contract.sh checks it in CI.

## Deploying

deploy/ is the compose project for cloud.example (the address is
PUBLIC_URL and PUBLIC_HOST in deploy/.env, nowhere else): Hearth, its own
Postgres, Valkey, ClamAV (the virus scan), Qdrant (search by meaning
over mail), the office engine Hearth Office (office.example; it
also turns office files into PDFs for the PDF tools) and Vaultwarden
(Passwords' server, vault.example for Bitwarden's apps), behind Caddy (/etc/caddy/sites/hearth.caddy). Hearth runs as
two containers of one image: hearth (HEARTH_ROLE=web) answers people,
and hearth-jobs (HEARTH_ROLE=jobs) does all background work under a
12 GB memory cap, a quarter of web's processor weight and at most eight
processors, started once web is healthy (web: 16 GB and eight; the
office engine 8 GB and eight, Postgres 4 GB, ClamAV 10 GB; doubled on
2026-12-07). A deploy
of the part `server` replaces only those two, the web one with no
request refused: a second web container, the bridge (hearth-bridge, the
profile `bridge`, port 8187), takes the requests while it is replaced
(deploy/rollover.sh, which lists the steps; the admin manual, "Upgrading
without downtime"); the office engine,
Vaultwarden and ClamAV are parts of their own (below), Postgres's
settings are the part `database` (README, "Database"), and Valkey,
Qdrant and the backup store are started once by hand and keep running
(`docker compose up -d hearth-qdrant`, for example). The backup store,
hearth-backup-store (Silo, an S3 store, in deploy/data/backup-store), is
where Administration > Backups writes, as user hearth-backup limited to
bucket hearth-backup; its root password is
/srv/secrets/hearth-backup-store-root-password. TRUSTED_PROXIES in the
compose file lists the gateway of every Docker network the Hearth
container is on: Caddy's connection arrives from one of them, and with
only one listed every visitor is recorded under the proxy's address.
Settings in deploy/.env (see deploy/.env.example); the master key, the
SMTP password, the LiteLLM key, Qdrant's key, Apple's push key
(apns-key.p8), Firebase's service account key for Android push
(fcm-service-account.json), Vaultwarden's admin token (plain for Hearth, its Argon2
hash for Vaultwarden) and the mail provisioning key in deploy/secrets/ (all
written by deploy.yml from SOPS, `-e parts=settings`); files in
deploy/data/files. deploy/data/sync-lineage (owned by 65532, mode 700)
holds the sync restore guard's value (SYNC_LINEAGE_DIR): it is left out
of the backup and never written by a restore, so a database put back
from a backup is noticed and every sync device lists its folders again.

Hearth's two containers run with a read-only root file system, no Linux
capabilities and no-new-privileges (x-hearth-hardening in the compose
file). They write only to their mounts (data/files, data/office,
data/sync-lineage and the volumes backup-work, typst-packages,
immich-cache and scratch) and to /tmp, a 256 MB tmpfs. The large
temporary files (the engines' job folders, notes and workbook imports,
OneNote's pages, OneDrive's spool) go to SCRATCH_DIR on the volume
scratch: web's in /data/scratch/web, jobs' in /data/scratch/jobs, each
emptied of leftovers by its container at start (internal/scratch). A
tmpfs is memory inside the container's limit and is never swapped, so
only small files stay there. A command run with `docker compose exec`
that writes a file (`--report FILE` of the importers) must write it
under /tmp or a mount. A stop waits up to 80 s (stop_grace_period):
SHUTDOWN_SECONDS (30, set in the compose file, refused from .env or the
shell) for uploads and downloads in flight, then the stop's own steps
(web 28 s, jobs 26 s; internal/stopping, `hearth stop-budget --json`),
and a margin; an idle container stops in about a second. To change
SHUTDOWN_SECONDS, change stop_grace_period by as much:
deploy/compose_test.go checks the two against the code.

New members' mailboxes (Administration, Mailboxes) are connected to the
example.org mail server, Hearth Mail: MAIL_PROVISION_URL is
https://mail.example and MAIL_PROVISION_TOKEN_FILE is
deploy/secrets/mail-provision-key, in ops-ansible's
`secrets/hearth.sops.yaml` (`files: mail-provision-key`), with a copy in
/srv/secrets/hearth-mail-provision-key. It is the API key of
maintainer@example.org, an account with no password. Its role
was "Hearth provisioning" (the User role plus managing accounts and
reading domains), which could not change a mailbox whose account is an
administrator on the mail server; Hearth's admins are the mail admins,
so the account is given the administrators' role when several mailboxes
per person is deployed (docs/todo.md, "Hearth Mail").
Making mailboxes stays off until an admin switches it on there with a
domain and address pattern. To replace the key: make a new one for that
account over the mail server's management API (an administrator's API
key; the server has no console since 2026-12-06), write it to both
places, run the settings deploy, then delete the old key.

The channel Hearth Mail calls (INTERNAL_LISTEN, MAIL_SERVICE_KEY_FILE)
is not set on live yet. To set it: make a key (`openssl rand -hex 32`)
as a secrets file of both containers (Hearth's MAIL_SERVICE_KEY_FILE,
Hearth Mail's HEARTH_MAIL_HEARTH_KEY_FILE), give the two containers a Docker
network of their own (internal, nobody else on it), set INTERNAL_LISTEN
to Hearth's fixed address there (`172.31.187.2:8081`) and Hearth Mail's
HEARTH_MAIL_HEARTH_URL to `http://172.31.187.2:8081`, and publish that port
nowhere: not in Caddy, not as a host port. Hearth refuses a name or a
listener without its address (`hearth:8081`, `:8081`, `0.0.0.0`): that
could serve the channel on every network the container joins. The
commented lines in deploy/docker-compose.yml are the example. Switching
it on there takes three edits:

- uncomment the `mail-channel` network at the bottom;
- turn the `hearth` service's `networks:` list into a mapping (each
  network a key, `{}` for the existing ones) and add
  `mail-channel: {ipv4_address: 172.31.187.2}`; a list entry cannot
  carry the address, and without the fixed address INTERNAL_LISTEN
  names nothing;
- in the mail server's compose file, join the external network by its
  full name, the project's name first: `hearth_mail-channel` (the
  project here is `hearth`). To replace the key, change
the file on both sides and restart both.

Going back to a Hearth from before app passwords for mail (migration
00171) on the same database, without restoring the dump: hold the Mail
app passwords first (deploy/rollback/mail-app-passwords-hold.sql), and
release them once a newer Hearth runs again
(mail-app-passwords-release.sql). The older Hearth knows no scopes and
would let a Mail password open the person's files; held, each keeps its
row but its stored hash is swapped for a random value, and release puts
back exactly those. The holds are kept in app_password_holds, so
Hearth's own backup carries them. ops-ansible's deploy does both by
itself (its automatic rollback, and a deploy of an older commit: the
hold before the older image starts, the release after the next passed
deploy of the server); anything else, such as starting `hearth:previous`
by hand, needs them by hand (docs/manual/admin/upgrades.md):

```sh
docker compose exec -T hearth-postgres psql -U hearth -d hearth < rollback/mail-app-passwords-hold.sql
```

Updates go through ops-ansible: `ansible-playbook deploy.yml -e apps=hearth`
builds the image at a commit, dumps the database, releases and checks
`/readyz`, and rolls back on a failed check. The server's image builds
the PDF engine at pdf/ENGINE_REV from the engine's checkout on the server
(the build context pdfcraft-git); a plain `docker build --ssh
default=<key> .` fetches that commit from Forgejo instead. The parts are `server`,
`office`, `languagetool`, `vault`, `scan`, `calls`, `signer`, `settings` and `database` (only
when named: it restarts Postgres); `-e parts=server`
(or a comma-separated list) deploys only those. The office engine is the
part `office`: deploy/office/Dockerfile names its published image by
digest, so its "build" only pulls; a new engine is a new digest there.
It keeps no state and is not backed up. Its secrets (OFFICE_JWT_SECRET,
OFFICE_ENGINE_KEY) are in deploy/.env, and Hearth is given both (the
first signs Convert to PDF); data/office is the folder Hearth
shares with it (owned by 65532). LanguageTool is the part
`languagetool` (deploy/languagetool/Dockerfile; no state, on the internal
network `proofing` with Hearth only), and Vaultwarden the part `vault`
(deploy/vaultwarden/Dockerfile); Talk's LiveKit is the part `calls`
(deploy/livekit: the published image by digest and livekit.yaml; on the
host's network, signalling on 127.0.0.1:7895 behind Caddy at
calls.example, media on UDP 7897 and TCP 7896, TURN over TLS
through 443 at calls-turn.example; no state; a recreate ends the calls
under way). The profile signer is the part `signer` (deploy/signer/Dockerfile,
built from the repository's root; on the internal network `signing` with
Hearth's web only; its secret secrets/signer-secret from SOPS, owned by
the signer's user 65533 and readable by Hearth's group 65532; the
certificate a copy of the front's for Hearth's host (PUBLIC_HOST) in
data/signer-cert, made by ops-ansible's nginx role on every renewal; its
state in the volume signer-state, not backed up). Vaultwarden, unlike the engines, keeps state, every
vault, in deploy/data/vaultwarden (SQLite), which Hearth's backup holds.
Its sign-ups, invitations, mail and own web vault are off: Hearth makes
the accounts (and deletes or disables one with its Hearth account), and
Caddy refuses its admin page from outside. Its page folder
(WEB_VAULT_FOLDER) holds only Bitwarden's WebAuthn connector pages and
Hearth's page for adding a security key, built into the image with
Hearth's address (the build argument HEARTH_URL, which ops-ansible
passes); Caddy gives that page a policy of its own (no frames). Mail stays
off on purpose: Vaultwarden's email two-step needs its mail switched on,
which stops Hearth making vault accounts (docs/decisions.md). After the first deploy, set Office's
addresses once: `docker compose exec hearth /hearth office set
--hearth-office-url https://office.example
--hearth-office-internal-url http://hearth-office --wopi-url
http://hearth:8080 --wopi-allow 172.31.184.0/24`. By hand:

```
cd deploy
docker compose build hearth && docker compose up -d
docker compose exec -T hearth /hearth user create --username NAME --admin < password-file
docker compose exec -T hearth /hearth user delete --username NAME
```

ClamAV is the part `scan` (deploy/clamav: the published image by digest
plus run.sh, which ends the container when clamd or freshclam ends, so
Docker starts it again). Its settings are in the compose file: four scans
at once (MaxThreads 4; more wait in clamd's queue with their streams on
disk), one signature database in memory at a time
(ConcurrentDatabaseReload no), streams up to 2000 MB read (at or above the
largest file Hearth sends, which the admin setting caps at 2000 MB), its
limits said rather than answered "OK" (AlertExceedsMax), four looks a
day for new signatures, and a 5 GB memory limit: about 1 GB loaded, and a
scan holds a decoded picture (about 340 MB for a 48-megapixel photo, 760
MB for 108), so four large photos at once reach 4 GB. In background mode
the checks run at most three scans at once, leaving a thread for the
rest. During a reload (about 25 s) or a restart (about 40 s) checks wait
and strict-mode uploads wait for it, up to CLAMAV_RETRY_SECONDS; past
that strict uploads are refused, never stored unscanned, and admins see
a notice in the web app, a notification and the hearth_virus_scanner_up
metric at 0. When both change, deploy `server` before `scan`.

Backups run nightly through ops-ansible's backup role (the Postgres dump,
the Valkey data, the files, Vaultwarden's database and folder, the
settings and the source), and, once an admin sets a target, through
Hearth's own (Backups). restic's cache is the named volume backup-work;
Vaultwarden's folder is mounted into Hearth read-only for its part.

## Kubernetes

The live server runs on Docker Compose; Hearth also runs on Kubernetes with
the Helm chart in deploy/kubernetes/hearth (its README.md has the values,
the companions and the known limitations). Pods keep nothing of their
own: sessions, locks and live events are in Valkey, metadata in Postgres,
files in S3 (`STORAGE=s3`). Postgres, Valkey, the S3 store and the
companions (Qdrant, LiteLLM, Hearth Mail, the Office engine, ClamAV,
LanguageTool, the profile signer, Vaultwarden, LiveKit) are yours to
provide, referenced by address.

```
helm install hearth deploy/kubernetes/hearth -f my-values.yaml
```

- Two Deployments of the one image, as on Compose: web (`HEARTH_ROLE=web`,
  behind the Service, the Ingress and an HPA) and jobs (`HEARTH_ROLE=jobs`,
  every background job, sized like Compose's hearth-jobs: 6Gi). A
  PodDisruptionBudget per role; an optional ServiceMonitor over both.
- Settings: `config` for both roles, `web.config` and `jobs.config` for
  one; secret variables in `secrets.env` and every `*_FILE` setting in
  `secrets.files`, from one or more Secrets. deploy/kubernetes/hearth/
  examples/full.yaml sets every companion and every secret file.
- Connections: Postgres's max_connections must cover every pod's pool
  at once, during a rolling update too: (web maxReplicas + 1 + jobs
  replicas + 1) x (DATABASE_MAX_CONNS + 5) + 5. With the chart's six web
  pods, one jobs pod and DATABASE_MAX_CONNS 10 that is 140, so 150. Use
  deploy/postgres/postgresql.conf as the starting point for your
  Postgres's settings, with max_connections raised to that, and load
  pg_stat_statements. Do not put pgbouncer in transaction mode in front of
  Hearth: its session advisory locks and LISTENs need their own server
  connections (README, "Database").
- Migrations run in a Job before each install or upgrade (`hearth
  migrate`, which needs only Postgres); the pods start with
  MIGRATE_ON_START=false. The Job runs while the previous release's pods
  still serve, which is safe because every migration keeps the previous
  release working (docs/migrations.md); a release whose notes say it
  breaks the previous one is upgraded with the Deployment scaled to 0
  first.
- On SIGTERM a pod reports itself not ready, ends its event streams (the
  browsers reconnect to another pod) and gives requests in flight
  SHUTDOWN_SECONDS to finish, then stays until each reader has the end
  of its response (at most 20 s more, beside the stop's own waits); the
  grace period covers that and the shutdown's own waits after it (71 s
  for web, 64 s for jobs by default).
- Non-root, read-only root file system, no capabilities. Temporary
  files go to a scratch volume of each pod's own (`SCRATCH_DIR`, a
  generic ephemeral volume: full, a write fails rather than the pod being
  evicted); /tmp, the backup's work folder, the Typst mirror and the
  Immich picker's cache are emptyDirs.
- The grace period follows each role's own SHUTDOWN_SECONDS and the
  server's stop budget (internal/stopping), which CI holds the chart to.
- The ConfigMap is an ordinary release resource (a rollback restores
  it); the migration Job carries its own settings.
- Hearth Mail's channel (`mailChannel`): web listens on its pod address,
  reachable only by the mail server's pods.
- The sync restore guard keeps a value that no restore may bring back.
  With `syncRestoreGuard.mode: kubernetes` it is a ConfigMap
  (`syncRestoreGuard.objectName`, SYNC_RESTORE_GUARD=kubernetes) that
  Hearth makes and renews through the API: the chart gives the web pods
  a ServiceAccount and a Role allowed get and patch on that one ConfigMap
  and create of ConfigMaps, and no shared volume is needed. The pods
  take turns renewing it under a Postgres advisory lock, and every write
  names the version it read. Keep the ConfigMap out of any backup of the
  namespace (it carries Velero's exclude label) and never restore it; a
  restore of the whole cluster's etcd brings it back, so after one run
  `hearth sync new-epoch`. If your NetworkPolicy enforcement sees the
  API server's own port, add it (often 6443) to
  `networkPolicy.egressPorts`. The default, `folder`, needs a
  PersistentVolumeClaim of your own (`syncLineage.claimName`), mounted
  by every web pod and kept out of your backups (SYNC_LINEAGE_DIR):
  ReadWriteMany when web pods run on several nodes; flock on it across
  machines is not tested.
- Not yet for clusters: Office's shared themes and fonts, the native apps'
  builds, a Typst mirror shared by the pods and Vaultwarden's folder for
  the backup (the chart's README, "Known limitations").
- CI renders the chart on every GitHub run (scripts/ci/chart-check.sh:
  helm lint, kubeconform, and a check that both roles exist, every
  `*_FILE` setting internal/config reads is mounted and each role's grace
  covers internal/stopping's budget).
- scripts/test-kubernetes.sh installs it on any cluster (`KUBECONFIG`,
  `HEARTH_IMAGE` loaded there, for example a one-node k3s) with two web
  pods and one jobs pod, and checks sign-in and sessions across pods, an
  upload and a download, requests reaching both pods, an upload and a
  download through a rolling restart, the event stream reconnecting, a
  request finishing on a pod being deleted, the HPA and the
  PodDisruptionBudget, then removes what it installed.

## Documents

- [The manual](docs/manual/README.md): the [user guide](docs/manual/user/index.md)
  and the [administration guide](docs/manual/admin/index.md), with the
  [configuration reference](docs/manual/admin/configuration.md); the same
  pages are in Hearth under Help
- [Roadmap](docs/roadmap.md): phases, what each delivers, when it is done
- [Left to do](docs/todo.md): everything still open, by area
- [Files](docs/files.md), [Spaces](docs/spaces.md),
  [Encryption](docs/encryption.md), [Signing to legal
  requirements](docs/signing-legal.md): how those parts work
- Plans: [Copilot v2](docs/copilot-v2.md), [the sync engine](docs/sync.md)
  and [its protocol](docs/sync-api.md), [Photos](docs/photos.md), [Notes
  v2](docs/notes-v2.md)
- [Performance](docs/performance.md): measured speed and the budgets
- [Architecture](docs/architecture.md): how it is built
- [Design](docs/design.md): the look, theming, and how to add a module
- [Decisions](docs/decisions.md): choices made and why
- [Progress](docs/progress.md): what was done last, what is next
- [Working rules](AGENTS.md): how code is written, tested and deployed here

## Credits

- The reader's Look up shows definitions and examples from
  [Open English WordNet](https://en-word.net/) (the Open English WordNet
  team, from Princeton WordNet;
  [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)) and words
  in other languages from [Wiktionary](https://en.wiktionary.org/)
  (Wiktionary contributors, extracted by [kaikki.org](https://kaikki.org/)'s
  Wiktextract; [CC BY-SA 4.0](https://creativecommons.org/licenses/by-sa/4.0/)),
  grouped by sense with long notes shortened. Phrases are translated by
  [LibreTranslate](https://github.com/LibreTranslate/LibreTranslate)
  (AGPL-3.0), run unchanged as its own server, with Argos Translate and
  OPUS-MT models. Settings, About lists them in the app.

- Presentations are measured and drawn in Carlito and Caladea (SIL OFL
  1.1, internal/slides/fonts/files holds their licences), and written on
  python-pptx's default template (MIT, internal/slides/pptx/NOTICE).
- The PDF engine is Hearth's own fork of
  [PdfCraft](https://github.com/storytold/pdfcraft) (MIT or Apache-2.0),
  kept as its own repository (projects/hearth-pdfcraft) and pinned by
  pdf/ENGINE_REV; signature
  text is subset with typst's [subsetter](https://github.com/typst/subsetter)
  (MIT or Apache-2.0).
- Text recognition reads with PaddleOCR's PP-OCRv6 small and tiny models
  (PaddlePaddle Authors, Apache-2.0) through
  [oar-ocr](https://github.com/greatv/oar-ocr) (Apache-2.0) on
  [ONNX Runtime](https://github.com/microsoft/onnxruntime) (MIT); the
  image carries their licences (ocr/LICENSE-MODELS, ocr/NOTICE).
- OneNote's files are read by [onenote.rs](https://github.com/msiemens/onenote.rs)
  by Markus Siemens (MPL-2.0), unchanged, inside onenote/ (onenote/NOTICE).
- Passphrases use the EFF's long word list (Electronic Frontier Foundation,
  [CC BY 3.0 US](https://creativecommons.org/licenses/by/3.0/us/)).
- Passwords' server is [Vaultwarden](https://github.com/dani-garcia/vaultwarden)
  (AGPL-3.0), run unchanged; Hearth's Bitwarden client is its own, written
  from Bitwarden's published documentation. vault.example serves
  Bitwarden's three WebAuthn connector pages from the web vault build in
  Vaultwarden's image (Bitwarden, GPL-3.0), unchanged.
- PDFs are drawn in the browser by [pdf.js](https://mozilla.github.io/pdf.js/)
  (Apache-2.0) and thumbnails by [PDFium](https://pdfium.googlesource.com/pdfium/)
  (BSD-3-Clause, Apache-2.0).
- Markdown is read by [marked](https://marked.js.org/)'s lexer (MIT); Hearth
  draws it itself.
- Typst documents are compiled by [Typst](https://github.com/typst/typst)
  0.14.2 (Apache-2.0), on the server as its release binary and in the
  browser through [typst.ts](https://github.com/Myriad-Dreamin/typst.ts)
  0.7.0 (Apache-2.0); the source editor is
  [CodeMirror](https://codemirror.net/) 6 (MIT). The bundled fonts are
  Libertinus Serif (SIL OFL 1.1), Inter 4.1 (SIL OFL 1.1), New Computer
  Modern Math (GUST Font License) and DejaVu Sans Mono (Bitstream Vera
  licence, public domain changes); typst/fonts holds their licences.
