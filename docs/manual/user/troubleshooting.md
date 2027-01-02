# Troubleshooting

This page lists the messages Hearth shows, word for word, with what each
one means and what to do. Messages are grouped by area: signing in, apps
and devices, files, sharing, Office, PDF and pictures, and the Copilot.

> Note: If your message is not here, or the steps do not help, contact
> your administrator. Tell them the message, the time it appeared and what
> you were doing.

## Checking the basics first

- Use a supported browser: Safari 18 or later (also on iPhone and iPad),
  a current Chrome or Edge, or Firefox 128 or later.
- Reload the page. Hearth reconnects its live updates by itself after a
  network break, but a page left open for days may need a reload after an
  update.
- Check the address. Hearth works only at your organisation's own
  address, for example `https://hearth.example.org`.

## Signing in

### "Wrong username or password"

Check the spelling and that Caps Lock is off. You can sign in with your
username or your email address.

### "Too many tries. Wait 1 minute."

After two wrong passwords Hearth makes you wait, and the waits grow: a
minute, five minutes, then a day for that kind of sign-in. Wait for the
time shown.

> Note: The count is per account and per kind of secret, so your usual
> browser or phone may still let you in. An administrator can reset your
> password if you have forgotten it.

### "Wrong code"

An authenticator code is valid for only about 30 seconds. Check that the
time on your phone is set automatically, then type the newest code. If
you lost the phone, select Use a backup code.

### "This space doesn't exist, or you're not a member", "... isn't shared with you"

The link is wrong, what it led to was deleted, or it is not shared with
the account you are signed in as, which the page names. Select Switch
account if you have another one, ask the person who sent the link to
share it with you, or for a space select Ask to join.

### "... isn't available to this account"

The app the link belongs to is switched off for you or for everyone, or
guests cannot use it. Ask your administrator.

### "This account is disabled"

An administrator has switched your account off. Ask them.

### "This invitation can no longer be used"

The invitation link expired, was used already or was withdrawn. Ask for a
new one.

### "Sign in through your organisation again", "That sign-in took too long. Try again."

The round trip to your organisation's sign-in page was interrupted or
took too long. Start again from Hearth's sign-in page.

### "There is no account for this sign-in"

Your organisation signs you in, but no Hearth account matches yours, and
your organisation has not set Hearth to make one at the first sign-in.
Ask your administrator for an invitation.

### "Sign-in was cancelled"

You closed or refused the sign-in at your organisation's page. Try again.

### The passkey prompt does not appear

Passkeys need a browser and device that support them, and the passkey
must be on this device or in a password manager it can reach. Select Use
a password, or use another second step.

### You are signed out after a while

Your organisation may sign people out after a period without use. A
dialog titled "Signing out" warns you a minute before; select Stay signed
in. Sessions also end after a longest time your organisation sets, after
which you sign in again.

## Apps and devices

### "Wrong username or app password"

Apps such as the desktop and phone sync apps, calendar apps and WebDAV drives need an
app password, not your account password. Make one in Settings > App
passwords. If it was revoked, the app must sign in again.

### "This request has expired. Start again on the device."

The Connect a device page waits only two minutes. Start the connection
again on the device and allow it straight away.

### "Too many wrong codes. Start again on the device."

The code was typed wrong five times, so the device was refused. Start
again on the device.

### "Guests cannot sync"

Guest accounts can use Hearth in the browser only.

### The Hearth app shows "Update Hearth"

Your organisation no longer supports that version. Install the newer one;
see [Installing the Hearth app](phone-apps.md#installing-the-hearth-app).

### Mail is missing from the Hearth app

The Hearth app has no Mail. Read your mail in Hearth in the browser, or
in your phone's own mail app through ActiveSync when your organisation's
mail server offers it.

### Contacts or calendars stop syncing on the phone

The app password they use may have been revoked, for example by Wipe all
my devices.

1. In the Hearth app, open Settings > Contacts and Calendar.
2. Select Remove, then Add again.
3. On an iPhone, also remove the old profile in Settings > General > VPN
   & Device Management.

## Files and uploads

### "Not enough storage space"

You have used all the storage your organisation gives you. The account
menu shows how much you use. Empty the trash (Files > Trash > Empty
trash), delete large files you no longer need, or ask for more.

### "The file was refused: it contains a virus"

The virus scan found something in the file, and it was not stored.

> Warning: Do not open your local copy of the file. If you are sure it is
> safe, ask your administrator.

### "Virus scan unavailable: try again in a minute"

The scanner is restarting or updating. Upload again a minute later.

### A file is marked "Virus found"

The scan found something after the upload. The file stays where it is,
and you and your administrators were notified. Delete it from the file's
details unless your administrator tells you it was a false alarm.

### "The file is locked"

Someone, or an app, has the file open for editing and locked it. Wait
until they close it, or ask them. A document you just closed in Office is
free again after a few seconds.

### "Something is already there", "The destination exists"

A file or folder with that name already exists where you are moving,
copying or uploading. Rename one of them.

### A change you made is missing

Look in the file's Versions in its details pane: every overwrite keeps
the earlier version. Deleted items are in the Trash until it expires.

### Two devices changed one file

Hearth accepts the first change and refuses the second, so nothing is
overwritten unseen. The Hearth app asks you to choose Keep both, Replace
or Discard. A desktop sync app keeps your version as a conflict
copy beside the file.

## Sharing and links

### "This link does not exist or has expired"

The link was removed, its end date passed, or your organisation's policy
no longer allows links like it. Ask whoever sent it for a new one.

### "This link was downloaded as often as allowed"

The link had a download limit, and it has been reached.

### "Downloading is switched off for this link"

The owner allowed viewing only.

### "Your organisation does not allow public links"

Your organisation's sharing policy has public links off for you. Share
with the person's account instead.

### "Your organisation does not allow sharing with people outside"

Sharing with guests or other servers is off. Share inside your
organisation only.

### "That person has not set up encryption keys"

You can share an end-to-end encrypted folder only with someone who has
set up keys in Settings > Encryption. Ask them to do that first.

## Office

### "Office is not available to you"

Your organisation lets only some groups use Office. Ask your
administrator.

### "Office is switched off on this server", "The office engine cannot be reached"

Office is off, or its server is down. Download the file and open it on
your computer, or try later.

### "The office engine is busy; try again in a moment"

Converting to PDF waits for a free slot. Try again.

### "This file is too large for the office engine to convert"

Convert a smaller file, or convert it on your computer.

### The editor stays blank

Office loads from its own address. A browser extension that blocks
frames or third-party pages can stop it. Allow your organisation's Office
address in the extension.

## PDF, the reader and pictures

### "The file is too large for the PDF tools (512 MB at most)"

Split the file on your computer first, or work on a smaller copy.

### "This book is too large to read here (at most 100 MB)"

Download the book and read it in an app on your device.

### "Text recognition is not set up on this server", "Picture tools are not set up on this server"

Your organisation has not installed that part.

## The Copilot

### "The Copilot is not set up on this server"

Your organisation has not connected a model.

### "Your organisation has switched the Copilot off for you"

Its AI policy covers you. Ask your administrator.

### An answer stopped, failed or says what it did not find

The Copilot always answers. When a question takes all of its steps, two
minutes of searching or more reading than fits, it answers from what it
found and says what it did not find and where it looked. Under such an
answer, and under one that was stopped, cut off or failed, select
Continue. The Copilot carries on from where it stopped without searching
again.

> Note: A lost connection, such as a phone locking, does not lose an
> answer. Open the chat again: it shows what the server saved, finished or
> with Continue.

### The Copilot says it cannot read a folder

It never reads end-to-end encrypted folders, folders you kept out of
search (Settings > Search), or parts switched off under Settings >
Copilot > Uses.
