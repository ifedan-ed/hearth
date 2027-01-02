# Mail

Mail shows the mail of every mailbox you connect to Hearth. You can
connect your organisation's own mailbox, Gmail, Outlook and Microsoft
365, or any other mail server that speaks IMAP. Your mail stays on those
servers. Hearth keeps only what it needs to reach each mailbox, and the
passwords it keeps never reach your browser.

This page covers:

- adding and removing mailboxes;
- reading, writing and scheduling mail;
- signatures, invitations and searching;
- out of office replies, rules and blocked senders.

![Mail with the folders, the conversation list and an open message.](../images/mail-inbox.png)

> Note: The Hearth phone and desktop apps do not include Mail. On a
> phone or tablet, read your mail in Hearth in the browser, or in the
> device's own mail app through ActiveSync when your organisation's mail
> server offers it.

## Your Hearth Mail address

If your organisation gives you a Hearth Mail address, it is already
connected. It is listed first under Mailboxes, and new mail is sent from
it unless you choose another address. Only an administrator can remove
it.

An administrator can give you further mailboxes of your organisation
(a shop's address, an older address of yours). They appear in Mail by
themselves, each with its own folders, and you are never asked for a
password. You cannot remove them, but you can hide one or change their
order: see [Hiding and ordering mailboxes](#hiding-and-ordering-mailboxes).

Signing in to Hearth does not open any other mail by itself. Each
mailbox you add signs in on its own.

## Adding a mailbox

1. In Mail, select Add mailbox at the end of the Mailboxes list. If you
   have no mailbox yet, Mail opens on the Add a mailbox page instead.
2. Type your email address, or the mail server's address, and select
   Continue. Hearth finds out how that server signs in.
3. Sign in the way the next page offers:
   - Sign in with Google, Sign in with Microsoft, or Sign in with the
     server's name. You sign in on the provider's own page and come
     back to Hearth.
   - A user name and a password or app password.
   - For servers that use them, tick API token and paste the token
     instead of a password.
4. For an IMAP mailbox, check the incoming (IMAP) and outgoing (SMTP)
   servers. Hearth fills them in when it can find them. If it cannot,
   type the Server, Port and Security for each, as your provider
   describes them.
5. Select Add mailbox.

![Adding a mailbox: the address step.](../images/mail-add-mailbox.png)

> Note: Many providers, Gmail and iCloud among them, need an app
> password that you make in your account settings there. Your usual
> password does not work.

> Note: If Hearth says the mail server is busy, wait a minute and select
> Add mailbox again. Mail servers limit how many requests one mailbox
> may make, and your other mail apps count towards that limit too.

> Note: Your organisation can allow only certain mailboxes. Hearth then
> refuses the others when you add them. A mailbox added before such a
> rule shows "Switched off" and stops syncing; nothing is deleted on its
> server.

## Switching between mailboxes

With more than one mailbox, All mailboxes shows them together: one
Inbox, one Sent and so on, each message marked with its mailbox's
colour. Select a single mailbox to see only its folders, including the
folders you made yourself.

On a phone, the mailboxes are in a sheet behind the picture in Mail's
header.

A mailbox that needs attention says so under its name: "Signed out",
with a Sign in button, or "Not reachable" when its server does not
answer. The other mailboxes keep working.

To change a mailbox's colour, go to Mail settings and select the dot
next to the mailbox.

## Using a group mailbox

A group mailbox belongs to a group, such as a front desk or a team, and
its members share it. When your admin makes you a member, the mailbox
appears in your list of mailboxes, after your own. You do not sign in to
it and it has no password of its own.

Select it to see its folders and mail. Reading, starring, moving,
deleting and searching work as in your own mailbox, and new mail appears
as it arrives. Whether a message is read or starred is the same for every
member: a message you open is read for the others too.

A message you write or answer there is sent from the group's address.
Your name goes with it as the sender, and the copy is kept in the group's
Sent folder, where the other members see it under "Sent by" with your
name.

Search covers the group mailbox while it is the one selected. All
mailboxes, search by meaning and the search box in the header show your
own mail only. Snooze, Send later and reminders are not offered in a
group mailbox.

When you are no longer a member, the mailbox leaves your list and Hearth
tells you that it is no longer available.

## Removing a mailbox

1. Select Mail settings at the foot of the navigation.
2. Under Mailboxes, select the bin next to the mailbox.
3. Confirm with Remove mailbox.

The mailbox is disconnected from Hearth. Its mail stays on its server.

Your Hearth Mail address and the mailboxes an administrator gave you
have no bin: only an administrator takes them away.

## Hiding and ordering mailboxes

1. Select Mail settings at the foot of the navigation.
2. Under Mailboxes, select the arrows next to a mailbox to move it up or
   down. Your Hearth Mail address stays first.
3. To take a mailbox out of Mail's lists, select Hide next to it (the
   crossed-out eye). It moves to the end of the list, marked Hidden.
4. To bring it back, select Show.

A hidden mailbox stays connected and keeps receiving mail. It is only
left out of the navigation, All mailboxes and the sender list.

## Reading mail

Mail arrives by itself, so there is nothing to refresh. The unread count
also shows in the launcher on every screen.

The list shows 50 conversations at a time. Next and Previous under it go
through the rest.

Select a conversation to read it. The toolbar above the message has
Archive, Delete, Junk, Snooze, Mark as unread, Move to and More. More
holds Print, Save to Files, Block sender, Unsubscribe (when the sender
offers it), Schedule a meeting and Similar messages.

### Looking up a sender or recipient

Select a name at the top of a message to open that person's card: the
sender, or anyone after to, cc, bcc or reply to. The sender's name on a
folded message of the conversation opens it too. The card shows the
person's name and full address.

![A person's card under the sender's name.](../images/mail-person-card.png)

- Select Copy address to copy the address.
- Select New message to write to the person.
- Select Add to contacts to save the person in your contacts. For
  someone who is a contact already, select Open contact.
- Select Search mail to list your mail with the person.

### Acting on several conversations

Select several conversations: hold Ctrl or Shift on a computer, or press
and hold on a phone. The bar that appears marks them read or unread,
stars, archives, deletes or moves them to Junk.

Archiving, deleting or moving a conversation takes its messages out of
the folder you are in. Your own answers stay in Sent. In Trash, Delete
asks first, then removes for good only the messages that are in Trash.

### Starring a conversation

A conversation is starred when any message in it is starred. Point at
its row and select the star, or press s. Star marks the newest message
of the conversation that is not a draft. Unstar removes the star from
every message in it. Starred conversations are listed in the Starred
folder.

### Snoozing a conversation

Select Snooze and pick a time, such as Tomorrow or Next week, or a date
and time of your own. The conversation leaves the Inbox, waits in
Snoozed, and comes back to the Inbox at that time.

To bring it back early, open it from Snoozed and select Unsnooze.

### Saving attachments

Each attachment has Download and Save to Files. Save to Files puts a
copy in a folder you choose in your Files, without downloading it to
your device first. To save into a new folder, click New folder in the
chooser, type its name and press Enter (see
[Choosing a folder](files.md#choosing-a-folder)).

To sign a PDF someone sent you, open the attachment and click Sign.
Choose the folder to save it to: it opens there, with Sign and Request
signatures.

A message with several attachments also has Save all to Files under
them. Choose a folder and select Save here: every attachment is copied
there. Saving the same message into the same folder again does not
make second copies. Another file that is there under the same name
stays: the attachment is saved beside it with a number, such as
"invoice (2).pdf".

To save a sender's attachments as their mail arrives, tick Always save
from (their address) here before you select Save here. From then on
each message from that sender with attachments is saved into that
folder by itself, in your own mailbox. If that cannot be done, you get
a notification. The message itself is not
changed: your phone and other mail apps still show the attachments.
To stop, open Mail settings and remove the sender under Saving
attachments.

### Keyboard shortcuts

Press ? in Mail for the full list.

| Key | Action |
| --- | --- |
| c | New message |
| / | Search |
| j, k | Next and previous conversation |
| r, a, f | Reply, Reply all, Forward |
| e | Archive |
| # | Delete |
| ! | Junk |
| b | Snooze |
| s | Star |
| u, Shift+i | Mark unread, mark read |
| Ctrl+Enter | Send |
| Esc | Close |

## Writing a message

1. Select New message, or press c.
2. Fill in To. Names and addresses are suggested from your
   organisation, your contacts and your Other contacts, in that order.
   Select Cc Bcc to add those lines. Select a recipient's name to see
   the address; Copy address copies it.
3. Type a Subject and the message.
4. Select Send, or press Ctrl+Enter. An address still being typed in To,
   Cc or Bcc is added first. If it is not an email address, the message
   is not sent and Hearth says which text is wrong.

For five seconds after you send, a notice offers Undo. Undo reopens the
message as it was.

![The composer with the formatting toolbar.](../images/mail-composer.png)

The composer opens in a corner of the window. Use Full window to give it
the whole window, or Open in a new window to keep writing while you read
other mail.

Drafts save themselves as you type, with their files, and the line at the
foot says "Draft saved". Closing the composer saves the draft too. If it
cannot be saved, the composer stays open. Select Discard to throw a draft
away.

### Choosing the sender

A reply is sent from the address the message was sent to. A new message
is sent from the selected mailbox, or from your Hearth Mail address when
All mailboxes is selected. A message started from an email link comes
from your Hearth Mail address (or your first mailbox). Use From to pick
another address. With a group mailbox selected, a new message is sent
from the group's address.

### Email links

An email link (mailto:) anywhere in Hearth opens a new message in Mail:
in a message, a contact, a file, Talk, Spaces, Notes or the Copilot's
answers. Everything the link gives is filled in: the recipients, Cc and
Bcc, the subject and the text, line by line. Hold Ctrl (Cmd on a Mac)
to open it in a new tab.

To have email links in other websites and programs open Hearth too,
select Use Hearth under Email links in Mail settings and accept your
browser's question. If you are signed out, you sign in first and the
message is waiting.

### Formatting a message

The toolbar has fonts and sizes, bold, italic, underline and
strikethrough, text and highlight colours, alignment, headings, bullets
and numbering, quotes, links, tables and pictures.

Paste or drop a picture into the text, or add one from Files, and drag
its handle to resize it. Text pasted from Word or Google Docs keeps its
headings, lists and tables.

To change the font and size that new messages start with, go to Mail
settings > Writing.

### Attaching files

- Attach files (the paper clip) adds files from your device.
- Attach from Files (the folder) adds files from your Hearth files
  without downloading them first.

Files larger than mail carries go as a Hearth share link instead of the
file itself, by themselves: the line under the attachments says so and
how much mail carries. The limit is the lower of the size your
administrator set and what your mailbox's server takes, for one file
and for all the files of a message together. You can choose Attach
instead for a file that still fits, or Send as link for a smaller file.
A link sent this way works like any other share link
([Sharing](sharing.md)).

> Note: The limit is 10 MB unless your administrator changed it.

### Links to your files

When a message links to one of your files in Hearth (its internal link,
from the file's Sharing panel) and goes to someone on Hearth who cannot
open that file, Send first asks Share before sending?. Share and send
shares the file with them so they can view it, then sends; Send without
sharing sends the message as it is. The share shows in the file's
Sharing panel, where you can remove it.

## Sending a message later

Select Send later (the clock next to Send) and pick a time. The message
waits in Scheduled and goes out at that time, even when every browser is
closed.

To change a scheduled message, open it in Scheduled and select Cancel
send. It becomes a draft again, with its files, and opens in the composer.

If the mail server refuses the message for good, such as for a recipient's
address it does not accept, a notification says "Not sent" with the reason.
The message stays in Scheduled.

## Getting a reminder when nobody replies

Turn on Remind me if no reply (the bell in the composer) and choose a
time. If nobody answers by then, the conversation comes back to your
Inbox. Conversations waiting for an answer show "No reply yet".

## Adding a signature

Each address you send from can have its own signature.

1. Go to Mail settings and, under Writing, select Edit next to
   Signatures.
2. Pick the address, then write the signature. It can have formatting
   and a picture.
3. Choose where it goes: New messages, Replies and forwards, or both,
   and whether it sits Above the quoted message or Below the quoted
   message in replies.
4. Select Save.

When you change From in the composer, the signature changes with it.

## Answering invitations

A meeting invitation shows as a card above the message, with the time,
the place, the people invited and any clash with your calendar.

- Select Accept, Maybe or Decline. The event goes into your Hearth
  calendar, and your answer goes back to the organiser from your
  mailbox. If the event is there already, your reminders and the dates
  changed since stay.
- When the organiser changes the meeting, the card says "Updated
  invitation" and offers Update calendar.
- A cancelled meeting offers Remove from calendar.

## Invitations in your calendar

An invitation that reaches your Hearth Mail mailbox goes into your
calendar by itself, as an event waiting for your answer. Nothing is
sent until you answer, from the card in Mail, from the event in
Calendar or from your phone.

- Updates to the meeting change the event. Your answer stays, unless
  the time changed.
- A cancellation marks the event cancelled. It stays in your calendar
  until you delete it.
- Answers to meetings you organise are put on your event.
- Only the organiser's mail changes or cancels an event. A message from
  another guest does not.
- Invitations that arrive while Hearth is stopped go in when it runs
  again.

To choose which invitations go in by themselves, open Mail settings
and pick under Add invitations to my calendar:

- From people I know (the default): your contacts, your Other contacts
  and people in your organisation.
- Always.
- Never: invitations wait in Mail until you answer them.

Mail that fails the sender's checks (DMARC) is never added.

## Adding dates from mail to your calendar

Other mail can mention a booking or an appointment. Hearth then offers
Add to calendar, and Join for a video meeting link. Once the event is in
your calendar, the button reads "In your calendar".

A deadline in a message, such as "due by Friday", can become a task or a
reminder with In your tasks or Remind me.

## Searching mail

Type in Search mail above the conversation list and press Enter. Hearth
asks each mailbox's server and shows what matches the words. The best
matches are first, then the others from the newest, 50 on a page.

If your organisation has search by meaning set up and it is on for you,
messages about the same thing are found even when they use other words.
Those are marked "Found by meaning".

To list mail on the same subject as a message, select Similar messages
in its More menu.

The search box in the header also finds a message by the files it
carries: their names, and the words in PDFs and Office documents. Words
in scans and pictures are found when your administrator has turned on
text recognition in mail.

Mail also appears in Hearth's search box in the header
([Search](search.md)).

> Note: To keep your mail out of search by meaning, turn off Search by
> meaning in Mail settings, or turn off the search of your mail in
> Settings > Search.

## Mail settings

Select Mail settings at the foot of Mail's navigation.

- Mailboxes: colours, the order, hiding and showing, signing in again,
  Out of office and Rules where the server offers them, and removing a
  mailbox. If your administrator forwards a mailbox, the address it goes
  to stands under it.
- Writing: signatures, and the default font and size.
- Invitations: which invitations go into your calendar by themselves.
- Saving attachments: the senders whose attachments are saved into a
  folder as they arrive ("Saving attachments" above), each with its
  folder and a button to stop. Shown once you have one.
- Notifications: Desktop notifications for new mail, also when no
  Hearth tab is open. Your browser asks for permission the first time.
  This is the same switch as Notifications in this browser in your
  [settings](settings.md#profile): it turns on Hearth's notifications in
  this browser for mail, calls, Talk messages and the bell together.
  New mail in the folder you are looking at shows only in the list.
- Email links: Use Hearth makes your browser open email links from
  other websites and programs in Hearth ("Email links" above).
- Search by meaning: on or off for your mail, with each mailbox's
  progress.

## Setting an out of office reply

1. In Mail settings, select Out of office next to the mailbox.
2. Turn on Out of office.
3. Choose the First day and Last day, or leave them empty.
4. Type a Subject and the Message.
5. Select Save.

The replies start when the First day begins and stop when the Last day
ends, in the time zone of the device you set them on.

## Sorting mail with rules

Select Rules next to a mailbox in Mail settings. A rule looks at From,
To or Cc, Subject or Mailing list, and moves the mail that matches to a
folder.

Tick Mark read to mark that mail as read as well. Leave Also the Inbox
now ticked to apply a new rule to the mail already in the Inbox.

## Blocking a sender

Select Block sender in a message's More menu. The sender is added to the
mailbox's Blocked senders, listed on the Rules page, where Unblock takes
them off the list.
