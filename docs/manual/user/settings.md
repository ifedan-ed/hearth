# Settings

Settings holds everything that is yours to choose: your profile, how
Hearth looks, how you sign in, and the choices of each app.

> Note: Some sections appear only when your organisation has set up the
> app they belong to, and guests see fewer of them.

## Opening your settings

Select the gear in the header, or select your picture and then Manage
account. The sections are listed on the left; on a phone they are a list
you open one at a time. Each section's page starts with its name and a
line saying what it holds, and its settings are grouped in cards.

![Settings with its list of sections and the Profile section open.](../images/settings.png)

The search field in the header also finds sections by name: type
"sessions" and select the result.

## Account

An overview of your account, the same as Home's Overview layout: Storage,
Activity, Sharing, Devices, Calendar, Tasks and Teams. See
[Home](home.md).

A guest whose organisation allows it also has Get a full account here
([Getting started](getting-started.md#getting-a-full-account)).

## Profile

Profile has two groups: Your details and Alerts.

Your username is shown but cannot be changed. You can change:

- Display name: the name others see beside your files, messages and
  comments.
- Email: where Hearth sends invitations, notifications and sign-in codes.

Select Save to keep your changes.

A new email address is yours only after you confirm it:

1. Type the address and select Save. Hearth mails a six-digit code to
   the new address.
2. Type the code in the field that appears and select Confirm. Hearth
   may ask for your password first.

The code works once, for ten minutes; select Save again for a new one.
Your old address gets a message saying the address was changed. Guests
cannot change their address, and on a server that sends no mail only an
administrator can set one.

Notifications in this browser shows Hearth's notifications on this
computer or phone, also when no Hearth tab is open: the bell's
notifications, new mail, calls and Talk messages. Your browser asks for
permission the first time. The switch is for this browser only; turn it
on in each browser you use. If the browser was told to block Hearth,
it reads Blocked in this browser, and only the browser's own site
settings can allow it again.

> Note: Browser notifications work only when your administrator has set
> them up on the server.

Email me mentions sends you a mail when someone mentions you in a
comment, besides the bell and your phones. It is on until you switch it
off, and needs an email address.

## Password

See [Changing your password](getting-started.md#changing-your-password).

## Appearance

![Settings, Appearance with the themes and the app order.](../images/settings-appearance.png)

- Theme: System (follows your device), Light, Dark, High contrast or Dark
  high contrast. The account menu has a quicker switch between System,
  Light and Dark.
- Dyslexia font: shows Hearth's text in a typeface made for readers with
  dyslexia.
- Home layout: Files first, Overview or Today. "The instance's" keeps the
  layout your organisation chose.
- Apps: the order of the apps in the launcher, and which ones are shown.
  Drag an app by its handle (or use the arrow keys on it) to move it, and
  use the switch beside it to show or hide it. Reset puts back your
  organisation's order.
- Primary colour: when your organisation allows it, your own accent
  colour. Use the instance's goes back to your organisation's colour.

Changes take effect at once.

## Meetings

Members can connect one account per service in Settings > Meetings.
If no external services are enabled, ask your administrator which
services your organisation allows.

1. Select Connect for Google Meet, Zoom, Microsoft Teams or Webex.
2. Sign in to the provider in the same tab. For Teams, use your work
   or school account.
3. Check what access the provider requests before you agree.
4. On returning to Hearth, check that the account shows Connected.

Your organisation may require approval. If you see Sign-in needed,
select Reconnect and use the same account. Select Refresh to check
the latest status. If the service is Unavailable, ask your administrator
whether the connection settings changed.

When scheduling is on, choose a connected account for a
[single event](calendar.md#adding-a-video-meeting-to-an-event) or a
[booking page](calendar.md#creating-a-booking-page). If you opened
Meeting accounts from an editor, return to that tab and select Refresh
services. BigBlueButton, Jitsi Meet and plugNmeet use a shared server
and need no personal account.

Select Disconnect and confirm to remove the saved access from Hearth.
To revoke permission at the provider, remove the app there too.
Disconnecting leaves existing meetings at the provider. Connecting a
different account requires disconnecting the first one.

> Warning: Disconnecting can stop existing invitations and booking
> pages from working. A new connection does not take over the old
> meetings. Check your upcoming events and booking pages first.

## Other servers

The people on other Hearth servers you are in touch with. Invite makes an
invitation link to send, and Accept takes a link or code somebody sent
you. See [Inviting someone on another server](sharing.md#inviting-someone-on-another-server).

## Immich

Your own Immich, connected with your own key, so that its photos can be
used in Hearth. See [Connecting your Immich](photos.md#connecting-your-immich).

## Saved pages

Your own ArchiveBox, connected with your own key. See
[Connecting your ArchiveBox](saved-pages.md#connecting-your-archivebox).

## Talk

These settings control what others see of you in Talk:

- Online status: whether others see that you are online.
- Last seen: whether others see when you were last online.
- Typing: whether others see that you are typing.
- Require two-factor to open messages: shown when you use two-factor
  authentication. When it is on, your Talk messages open only after a
  sign-in with your second step. Turning it off needs such a sign-in too,
  or one through your organization.
- Link previews: whether a link you send in a Standard chat gets a
  preview. On until you turn it off, for this browser only.

See [Talk](talk.md).

## Dictate

- Language: the language you dictate in.
- Speech model: the model that turns your speech into text. Default uses
  your organisation's choice.

> Note: If the section says "Dictate is not set up on this server", your
> organisation has not turned it on.

## Copilot

- Model: the model the Copilot answers with, from those your
  organisation allows. Default uses your organisation's choice.
- Make pictures: whether the Copilot may draw pictures, and Image model
  for which model draws them.
- Web search: whether the Copilot may search the web for things that
  change, such as news and prices.
- Show steps: how the steps the Copilot took are shown: Summary (one
  line while it works, and Summary under the answer), Listed (above each
  answer) or Hidden.
- Instructions: what the Copilot is told in every chat.
- Use memory and Memory: whether the Copilot remembers things between
  chats, and what it remembers.
- Read answers aloud and Voice: the voice for answers read aloud. "My
  Reader voice" uses the voice you chose for the reader.
- Uses: which parts of your account the Copilot may read: Mail, Files,
  "Calendar, contacts and tasks" and Notes. Switch one off and the
  Copilot neither searches nor reads it. Notes is your notebooks and
  everything in them; Files is everything else in Files, with the
  libraries of your spaces and your own tables. A file you attach to a
  question yourself is still read in that chat, a long book too (one
  from your notebooks only while Notes is on); other files, earlier
  uploads to the Copilot among them, are not. An Office document open
  beside the chat goes with your question only while the Copilot may
  read its file. The editor's quick actions (AI Tools) send the
  document's text when you ask for one, whatever the switches.
  Switching one off changes what the Copilot reads from then on: its
  earlier answers stay in their chats, and what you asked it to
  remember stays in its memory, until you delete the chat or the
  memory.
- Draft replies to new mail: the Copilot writes a reply to each new
  message that needs one and leaves it in Drafts for you; nothing is
  sent. Shown while Mail is on.

> Note: Some of these appear only when your organisation allows them.

See [Copilot](copilot.md).

## References

NCBI API key: your own key for PubMed searches, used by the references
tools and the Copilot. With a key, PubMed answers up to 10 requests a
second instead of 3. Select Add to enter it (Replace once one is set),
and Remove to delete it. Without one, your organisation's key (if any)
is used.

## Office

These settings control how the Office editor looks for you:

- Interface: Tabbed or Compact toolbars.
- Theme: As Hearth (follows your Hearth theme), Light or Dark.
- Zotero API key: lets the editor's citation tools read your Zotero
  library. Paste the key and select Save; Remove deletes it.

See [Office](office.md).

## Reader

- Read-aloud model and Voice: the voice books and documents are read
  aloud in. Default uses your organisation's choice.
- Reading speed: from 0.75× to 2×.

The Look up part lists the dictionaries and translation available for
looking up words while you read. See [Reader](reader.md).

## Two-factor and passkeys

See [Setting up two-factor authentication](getting-started.md#setting-up-two-factor-authentication)
and [Using passkeys](getting-started.md#using-passkeys).

## Encryption

Your encryption keys for end-to-end encrypted folders and links: setting
them up, your passphrase and recovery key, and the fingerprint others can
compare with yours. It also has All my files, at rest, which keeps every
file of yours encrypted on the server's disk. See
[Encrypted folders](encrypted-folders.md).

## App passwords

An app password lets one app or device into your account without your
real password: the desktop and phone sync apps, calendar and contacts apps, a file
manager over WebDAV, or a script. Give each device its own, so you can
revoke one without touching the others.

To create an app password:

1. Go to Settings > App passwords.
2. Type a Device name, such as "Laptop", and select Create.
3. A dialog named after the device shows your username and the app
   password, each with a copy button. Copy them into the app now.
4. Select Done.

> Note: The password is shown only once. If you lose it, create a new
> one.

The list shows when and from where each app password was last used.
Select Revoke to stop one; that device is signed out at once.

### App passwords for mail programs

If you have a mailbox on your organisation's mail server, an app password
can be made for a mail program such as Thunderbird, Outlook or Apple Mail
(IMAP and SMTP):

1. Type a Device name.
2. Under For, choose Mail.
3. If you have several mailboxes, choose under Mailbox which one the
   password opens, or keep All mailboxes.
4. Select Create. The dialog shows the address to sign in with and the
   password.

A password for All mailboxes signs in to each of your mailboxes: type
that mailbox's address as the username in the mail program. A password
for one mailbox opens that mailbox only, which suits a program or a
device that should reach nothing else. The list names the mailbox beside
such a password.

A password named Mail in the list is the one a mailbox already had on
the mail server before your organisation moved it to Hearth. It opens
that mailbox only, so the mail programs you had set up keep working. You
can revoke it like any other.

Phone profile, at the top of App passwords, downloads a profile that
sets up an iPhone or iPad's Contacts, Calendar, Reminders and Mail in one
step. See [Phone apps](phone-apps.md#without-the-hearth-app).

If you have a Hearth Mail address, Set up Android makes an app password
for the mail app on an Android phone. See
[Mail on Android](phone-apps.md#mail-on-android).

## Notes

- Web clipper: Clip to Hearth is a bookmark that saves the page you are
  reading into Notes. Drag it to your browser's bookmarks bar.
- Import notes: brings in notes from OneNote, Evernote (.enex), Joplin
  (.jex) or Markdown notes. Choose where they come From, pick
  the export file, and select Import.

See [Notes](notes.md).

## Devices

The devices connected to your account for sync. Select Remove to
disconnect one. See
[Seeing and removing devices](desktop-sync.md#seeing-and-removing-devices).

## Sessions

Every browser and app signed in to your account, with its address and
when it was last used. See [Signing out](getting-started.md#signing-out)
and [Wiping a lost or stolen device](privacy.md#wiping-a-lost-or-stolen-device).

## Tasks

Default list: where a new task goes when you add it from Today or
Upcoming, or when no list is named. It is your Inbox unless you choose
another list. If the list you chose is deleted, or you can no longer add
to it, new tasks go to the Inbox again. See [Tasks](tasks.md).

## Files

Upload folder: where Home's Upload button and uploads from a link put
files. Select Change and pick a folder.

Add shares to My files automatically: on until you turn it off. See
[Using what others share with you](sharing.md#using-what-others-share-with-you).

## External storage

You can mount folders from elsewhere into your own Files: S3, a Windows
share (SMB), SFTP, FTP, WebDAV, another Hearth or compatible server, Google Drive,
OneDrive or Dropbox, as your organisation allows.

To add external storage:

1. Go to Settings > External storage and select Add storage.
2. Choose the Kind and fill in what it asks for (an address, a username
   and password, or a key). Give it a Folder name.
3. Select Save, or Save and connect for Google Drive, OneDrive and
   Dropbox, which then ask you to sign in there.

The folder appears in Files. Check tests the connection. Remove takes the
folder out of Hearth and leaves its files where they are.

The storage must be reachable on the internet. For storage on your
organisation's own network, ask an administrator to add it.

Google Docs, Sheets and Slides are not shown in Files. A folder of a
Google Drive that holds one, or two files with the same name, can be
copied but not moved out of the Drive.

> Note: Passwords and keys for external storage are stored sealed on the
> server.

## Search

- Mail: whether your mail is searched. Switching it off takes your mail
  out of the search index at once.
- Personal ranking: among results that match equally well, what you work
  with comes first (documents you opened, edited or shared lately, and
  those from people you mail, meet or share with). Only your own searches
  use it. Clear forgets it.
- Folders kept out of search: type a folder of your own under "Folder to
  keep out of search" and select Keep out. Its contents are then not
  found by search or by the Copilot. Search again puts it back.

See [Search](search.md).

## Backups

You can send your own copies of your files every night to storage of your
own choosing (the same kinds as external storage).

To add a backup:

1. Go to Settings > Backups and select Add backup.
2. Give it a Name, choose the Kind and fill in where it goes. A folder
   named there that does not exist yet is made at the first run (or by
   Check).
3. Under Folders, pick the folders to copy. With none, all your files are
   copied.
4. Optionally:
   - Encrypt to age public key: paste an age public key, and the copies
     are encrypted so only its private key can read them.
   - Remove copies of deleted files: deletes a copy when you delete the
     file in Hearth. When this is off, copies stay.
5. Select Save (or Save and connect).

Each backup shows its last run. Back up now starts one as soon as the
server's backup before it is done (backups run one at a time, taking
turns), Check tests the target, Edit changes it, and Remove stops it
(the copies stay where they are). Every night switches the nightly run
off and on. After you connect an account again, the next run copies every
file anew, as it may be another account.

## Time zone

The time zone your calendar shows times in, and that reminders and
all-day events follow. "This device's" follows the computer or phone you
are using. Select Save after changing it.

## About

The dictionaries and translation works Hearth shows from others, with
their licences.
