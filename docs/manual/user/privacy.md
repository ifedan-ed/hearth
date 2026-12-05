# Privacy and security

Hearth runs on a server your organisation controls, not on a public cloud
service. This page explains:

- what Hearth keeps about you;
- who can read your files, and what administrators can see;
- what the Copilot reads;
- how to look after your sessions and devices, and what to do when one is
  lost;
- how to delete your data.

## What Hearth keeps

- Your files, with their earlier versions and the trash. Versions are
  thinned over time (many edits close together keep one version), and
  deleted items stay in the trash for a number of days your organisation
  sets (30 unless it chose otherwise) before they are removed for good.
- Your mail, if your mailbox is in Hearth or you connected one.
- Your calendars, contacts, tasks, notes, boards, tables and chats.
- Your Copilot chats, until you delete them.
- Records of security events, such as sign-ins, changes to your
  two-factor settings and administrators' actions (the audit log).
- For each signed-in browser and app: its address, the kind of device and
  when it was last used.

Hearth's own logs record numbers that identify things (an account, a
file, a job), never your file names, mail subjects, searches or the text
of your documents.

## Who can read your files

- You, and the people and groups you share with, as far as the share
  allows. See [Sharing](sharing.md).
- Anyone with a public link you made, while it works.
- Members of a space, for the space's libraries.

The people who run the server can reach the files stored on it, as with
any server. Two kinds of encryption change that:

- End-to-end encrypted folders are encrypted in your browser before they
  leave it. The server stores only what it cannot read, and neither the
  administrators nor the Copilot can open them. See
  [Encrypted folders](encrypted-folders.md).
- All my files, at rest (Settings > Encryption) keeps your files
  encrypted on the server's disk and in its backups.

> Note: Encryption at rest protects against a stolen disk or backup, not
> against the server itself, which holds the key.

Your organisation may also mark PDFs and pictures that you open view
only, or that others open through your links, with a watermark showing
who opened them and when.

## What administrators can see

Administrators manage accounts. They can reset your password and your
two-factor authentication, disable or delete your account, end your
sessions and wipe your devices.

If your organisation has turned on the audit of reads for you, Hearth
records who opened or downloaded which file, message, contact or event,
and when. Administrators can read and export that record.

> Note: The audit of reads is off unless your organisation switches it
> on.

Your organisation may also keep your deleted files, old versions and mail
for a set time, or put your account on legal hold, which keeps everything
until the hold is released, even what you delete. Deleting still works for
you as usual: items leave your view, but the organisation's copy stays.

## What the Copilot reads

The Copilot reads with your permissions and nothing more: your files and
those shared with you, your mail, your calendars, contacts and tasks,
your notes and the spaces you can read. It never reads end-to-end
encrypted folders.

- For a general question it answers from the model's own knowledge. It
  looks in your files, mail and the rest only when the question is about
  them ("my files", "this folder", a file you attached).
- It proposes actions, such as a draft reply, and does nothing on your
  behalf unasked.
- Settings > Copilot > Uses switches off the parts it may read: Mail,
  Files, "Calendar, contacts and tasks" and Notes.

> Note: The text the Copilot reads to answer you is sent to the model your
> organisation set up. Depending on that set-up, the model runs on your
> organisation's own hardware or at a provider it has an agreement with.
> Ask your administrator if you need to know which.

Your organisation can switch the Copilot off for everyone or for some
groups, limit its models, or turn off web search.

## Keeping items out of search

Search keeps an index of your files, mail and other items so it can find
them by their words and their meaning. Only your own searches read your
part of it. To keep a folder out of search, and so out of the Copilot's
reach as well, use Settings > Search. See [Search](settings.md#search).

## Reviewing your sessions and devices

Each place you are signed in has its own session.

- Settings > Sessions lists the browsers and apps signed in.
- Settings > Devices lists devices connected for sync.
- Settings > App passwords lists the apps that use an app password, and
  what each is for: Files and DAV (files, sync, calendars and contacts)
  or Mail (a mail program, with its calendars and contacts; it cannot
  open your files).

Remove anything you do not recognise.

Hearth notifies you when a new device is connected for sync. A browser or
phone you signed in with before is recognised as a known device, so wrong
passwords typed elsewhere do not lock you out of it.

## Wiping a lost or stolen device

1. From another computer or phone, sign in and go to Settings >
   Sessions.
2. Select Wipe all my devices and confirm with Wipe.
3. Sign in again and change your password in Settings > Password.

Wiping signs you out everywhere, including the browser you are using,
removes every app password and every sync device, and tells the Hearth
apps to delete their copy of your files, keys and cache when they next
connect.

To end only one session, select Sign out next to it instead.

> Note: An administrator can also wipe your devices for you from
> Administration > Users.

## Deleting your data

- Delete a file or folder and it goes to the trash, where you can restore
  it until it expires. Empty the trash to remove it sooner.
- Earlier versions go when the file is deleted for good, and older ones
  are thinned out over time. You cannot delete a single version by hand.
- Delete chats in the Copilot's history, notes in Notes, and so on in
  each app.
- Only an administrator can delete your account. Deleting it removes your
  files, versions, previews, trash, shares and sessions.

> Note: Your organisation's retention rules and legal holds, if any,
> apply on top of this. See
> [What administrators can see](#what-administrators-can-see).

## Keeping your account safe

- Turn on two-factor authentication, or add a passkey. See
  [Setting up two-factor authentication](getting-started.md#setting-up-two-factor-authentication).
- Keep your backup codes somewhere other than your phone.
- Give every app its own app password, and revoke the ones you no longer
  use.
- Allow a device on the Connect a device page only if you started the
  connection yourself a moment ago.
