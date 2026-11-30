# Settings

Settings holds everything that is yours to choose: your profile, how
Hearth looks, how you sign in, and the choices of each app. Open it from
the gear in the header, or from your picture and then Manage account.

![Settings with its list of sections and the Profile section open](../images/settings.png)

The sections are listed on the left (on a phone, as a list you open one
at a time). The search field in the header also finds sections by name:
type "sessions" and select the result.

Some sections appear only when your organisation has set up the app
they belong to, and guests see fewer of them.

## Account

An overview of your account, the same as Home's Overview layout:
Storage, Activity, Sharing, Devices, Calendar, Tasks and Teams. See
[Home](home.md).

## Profile

Your username is shown but cannot be changed. You can change:

- Display name: the name others see beside your files, messages and
  comments.
- Email: where Hearth sends invitations, notifications and sign-in
  codes.

Select Save.

## Password

See [Changing your password](getting-started.md#changing-your-password).

## Appearance

![Settings, Appearance with the themes and the app order](../images/settings-appearance.png)

- Theme: System (follows your device), Light, Dark, High contrast or
  Dark high contrast. The account menu has a quicker switch between
  System, Light and Dark.
- Dyslexia font: shows Hearth's text in a typeface made for readers with
  dyslexia.
- Home layout: Files first, Overview or Today. "The instance's" keeps the
  layout your organisation chose.
- Apps: the order of the apps in the launcher, and which ones are
  shown. Drag an app by its handle (or use the arrow keys on it) to move
  it, and use the switch beside it to show or hide it. Reset puts back
  your organisation's order.
- Primary colour: when your organisation allows it, your own accent
  colour. Use the instance's goes back to your organisation's colour.

Changes take effect at once.

## Talk

What others see of you in Talk:

- Online status: whether others see that you are online.
- Last seen: whether others see when you were last online.
- Typing: whether others see that you are typing.
- Require two-factor to open messages: shown when you use two-factor
  sign-in. When on, your Talk messages open only after a sign-in with
  your second step.

See [Talk](talk.md).

## Dictate

- Language: the language you dictate in.
- Speech model: the model that turns your speech into text. Default uses
  your organisation's choice.

If the section says "Dictate is not set up on this server", your
organisation has not turned it on.

## Office

How the Office editor looks for you:

- Interface: Tabbed or Compact toolbars.
- Theme: As Hearth (follows your Hearth theme), Light or Dark.
- Zotero API key: lets the editor's citation tools read your Zotero
  library. Paste the key and select Save; Remove deletes it.

See [Office](office.md).

## Copilot

- Model: the model the Copilot answers with, from those your
  organisation allows. Default uses your organisation's choice.
- Make pictures: whether the Copilot may draw pictures, and Image model
  for which model draws them.
- Web search: whether the Copilot may search the web for things that
  change, such as news and prices.
- Show steps: how the steps the Copilot took are shown above an answer:
  Collapsed, Expanded or Hidden.
- Read answers aloud and Voice: the voice for answers read aloud. "My
  Reader voice" uses the voice you chose for the reader.
- Uses: which parts of your account the Copilot may read: Mail, Files,
  "Calendar, contacts and tasks" and Notes. Switch one off and the
  Copilot neither searches nor reads it.

Some of these appear only when your organisation allows them. See
[Copilot](copilot.md).

## References

NCBI API key: your own key for PubMed searches, used by the references
tools and the Copilot. With a key, PubMed answers up to 10 requests a
second instead of 3. Select Set or
Replace to enter it, Remove to delete it. Without one, your
organisation's key (if any) is used.

## Reader

- Read-aloud model and Voice: the voice books and documents are read
  aloud in. Default uses your organisation's choice.
- Reading speed: from 0.75× to 2×.

The Look up part lists the dictionaries and translation available for
looking up words while you read. See [Reader](reader.md).

## Two-factor and passkeys

See [Two-factor sign-in](getting-started.md#two-factor-sign-in) and
[Passkeys](getting-started.md#passkeys).

## Encryption

Your encryption keys for end-to-end encrypted folders and links: setting
them up, your passphrase and recovery key, and the fingerprint others
can compare with yours. It also has All my files, at rest, which keeps
every file of yours encrypted on the server's disk. See
[Encrypted folders](encrypted-folders.md).

## App passwords

An app password lets one app or device into your account without your
real password: the Nextcloud apps, calendar and contacts apps, a file
manager over WebDAV, or a script. Each device should have its own, so
you can revoke one without touching the others.

1. Type a Device name, such as "Laptop", and select Create.
2. The dialog shows the Username and the App password. Copy them into
   the app now: the password is not shown again.
3. Select Done.

The list shows when and from where each app password was last used.
Select Revoke to stop one; that device is signed out at once.

## Devices

The devices connected to your account for sync. Select Remove to
disconnect one. See [Desktop sync](desktop-sync.md#seeing-and-removing-devices).

## Notes

- Web clipper: Clip to Hearth is a bookmark that saves the page you are
  reading into Notes. Drag it to your browser's bookmarks bar.
- Import notes: brings in notes from OneNote, Evernote (.enex), Joplin
  (.jex), Markdown or Nextcloud Notes. Choose where they come From, pick
  the export file, and select Import.

See [Notes](notes.md).

## Sessions

Every browser and app signed in to your account, with its address and
when it was last used. See [Signing out](getting-started.md#signing-out)
and [A lost or stolen device](privacy.md#a-lost-or-stolen-device).

## Files

Upload folder: where Home's Upload button and uploads from a link put
files. Select Change and pick a folder.

## External storage

Folders from elsewhere that you mount into your own Files: S3, a Windows
share (SMB), SFTP, FTP, WebDAV, another Nextcloud or Hearth, Google
Drive, OneDrive or Dropbox, as your organisation allows.

1. Select Add storage.
2. Choose the Kind and fill in what it asks for (an address, a username
   and password, or a key). Give it a Folder name.
3. Select Save, or Save and connect for Google Drive, OneDrive and
   Dropbox, which then ask you to sign in there.

The folder appears in Files. Check tests the connection; Remove takes
the folder out of Hearth and leaves its files where they are. Passwords
and keys are stored sealed on the server.

## Search

- Mail: whether your mail is searched. Switching it off takes your mail
  out of the search index at once.
- Personal ranking: among results that match equally well, what you
  work with comes first (documents you opened, edited or shared lately,
  and those from people you mail, meet or share with). Only your own
  searches use it. Clear forgets it.
- Folders kept out of search: type a folder of your own under "Folder to
  keep out of search" and select Keep out. Its contents are then not
  found by search or by the Copilot. Search again puts it back.

See [Search](search.md).

## Backups

Your own copies of your files, sent every night to storage of your own
choosing (the same kinds as external storage).

1. Select Add backup.
2. Give it a Name, choose the Kind and fill in where it goes.
3. Under Folders, pick the folders to copy; with none, all your files
   are copied.
4. Optionally:
   - Encrypt to age public key: paste an age public key, and the copies
     are encrypted so only its private key can read them.
   - Remove copies of deleted files: deletes a copy when you delete the
     file in Hearth. Off, copies stay.
5. Select Save (or Save and connect).

Each backup shows its last run. Back up now starts one at once, Check
tests the target, Edit changes it, and Remove stops it (the copies stay
where they are). Every night switches the nightly run off and on.

## Time zone

The time zone your calendar shows times in, and that reminders and
all-day events follow. "This device's" follows the computer or phone
you are using. Select Save after changing it.

## About

The dictionaries and translation works Hearth shows from others, with
their licences.
