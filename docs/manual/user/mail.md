# Mail

Mail shows the mail of every mailbox you connect: your organisation's
own mailbox, Gmail, Outlook and Microsoft 365, or any other mail server.
Your mail stays on those servers. Hearth keeps only what it needs to
reach each mailbox, and the passwords it keeps never reach your
browser.

![Mail with the folders, the conversation list and an open message](../images/mail-inbox.png)

## Your mailboxes

If your organisation gives you a Hearth Mail address, it is already
connected. It is listed first under Mailboxes, new mail is sent from it
unless you choose otherwise, and only an administrator can remove it.

Signing in to Hearth does not open other mail by itself: each mailbox
you add signs in on its own.

### Adding a mailbox

1. In Mail, select Add mailbox at the end of the Mailboxes list. When
   you have no mailbox yet, Mail opens on the "Add a mailbox" page
   instead.
2. Type your email address (or the mail server's address) and select
   Continue. Hearth finds out how that server signs in.
3. Sign in the way the next page offers:
   - Sign in with Google, Sign in with Microsoft, or Sign in with the
     server's name: you sign in on the provider's own page and come
     back to Hearth.
   - A user name and a password or app password. Many providers
     (Gmail and iCloud among them) need an app password made in your
     account settings there, not your usual password.
   - For servers that use them, tick API token and paste the token
     instead of a password.
4. For IMAP mailboxes, Hearth fills in the incoming (IMAP) and outgoing
   (SMTP) servers when it can find them. If it cannot, type the Server,
   Port and Security for each, as your provider describes them.
5. Select Add mailbox.

![Adding a mailbox: the address step](../images/mail-add-mailbox.png)

If your organisation allows only certain mailboxes, Hearth refuses the
others when you add them. A mailbox that was added before such a rule
shows "Switched off" and stops syncing; nothing is deleted on its
server.

### All mailboxes or one

With more than one mailbox, All mailboxes shows them together: one
Inbox, one Sent and so on, each message marked with its mailbox's
colour. Select a single mailbox to see only its folders, including the
folders you made yourself.

On a phone, the mailboxes are in a sheet behind the picture in Mail's
header.

A mailbox that needs attention says so under its name: "Signed out"
with a Sign in button, or "Not reachable" when its server does not
answer. The others keep working.

### Removing a mailbox

1. Select Mail settings at the foot of the navigation.
2. Under Mailboxes, select the bin next to the mailbox.
3. Confirm with Remove mailbox.

The mailbox is disconnected from Hearth. Its mail stays on its server.

In the same list you can change a mailbox's colour by selecting its dot.

## Reading mail

Mail arrives by itself; there is nothing to refresh. The unread count
also shows in the launcher on every screen.

Select a conversation to read it. The toolbar above the message has
Archive, Delete, Junk, Snooze, Mark as unread, Move to and More. More
holds Print, Save to Files, Block sender, Unsubscribe (when the sender
offers it), Schedule a meeting and Similar messages.

To act on several conversations, select them (hold Ctrl or Shift on a
computer, press and hold on a phone) and choose an action in the bar
that appears: mark as read or unread, star, archive, delete or junk.

### Snoozing

Snooze hides a conversation until a time you pick, such as Tomorrow or
Next week, or a date and time of your own. It comes back to the Inbox
then, and waits meanwhile in Snoozed. Open it from Snoozed and select
Unsnooze to bring it back early.

### Attachments

Each attachment has Download and Save to Files. Save to Files puts a
copy in a folder you choose in your Files, without downloading it to
your device first.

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

## Writing mail

1. Select New message (or press c).
2. Fill in To. Names and addresses are suggested from your contacts.
   Select Cc Bcc to add those lines.
3. Type a Subject and the message.
4. Select Send, or press Ctrl+Enter.

For five seconds after you send, a notice offers Undo. Undo reopens the
message as it was.

The composer opens in a corner of the window. Use Full window to give
it the whole window, or Open in a new window to keep writing while you
read other mail. Drafts save themselves as you type; the line at the
foot says "Draft saved". Select Discard to throw a draft away.

When you reply, Hearth sends from the address the message was sent to.
New messages come from the selected mailbox, or from your own Hearth
Mail address when All mailboxes is selected. Use From to pick another
address.

![The composer with the formatting toolbar](../images/mail-composer.png)

### Formatting

The toolbar has fonts and sizes, bold, italic, underline and
strikethrough, text and highlight colours, alignment, headings, bullets
and numbering, quotes, links, tables and pictures. Paste or drop a
picture into the text, or add one from Files, and drag its handle to
resize it. Text pasted from Word or Google Docs keeps its headings,
lists and tables.

To change the font and size new messages start with, go to Mail
settings, Writing.

### Attaching files

- Attach files (the paper clip) adds files from your device.
- Attach from Files (the folder) adds files from your Hearth files
  without downloading them first.

Files larger than the limit your administrator set (10 MB unless it was
changed) are marked "Too big · send as link". Hearth then sends a share
link to the file instead of the file itself. You can also choose Send as
link for a smaller file. A link sent this way works like any other share
link ([Sharing](sharing.md)).

### Sending later and reminders

Select Send later (the clock next to Send) to pick a time. The message
waits in Scheduled and goes out at that time even when every browser is
closed. To change it, open it in Scheduled and select Cancel send: it
becomes a draft again, open in the composer.

Turn on Remind me if no reply (the bell in the composer) to have the
conversation come back to your Inbox if nobody answers by the time you
choose. Conversations waiting for an answer show "No reply yet".

### Signatures

Each address you send from can have its own signature.

1. Go to Mail settings, and under Writing select Edit next to
   Signatures.
2. Pick the address, then write the signature. It can have formatting
   and a picture.
3. Choose where it goes: New messages, Replies and forwards, or both,
   and whether it sits Above the quoted message or Below the quoted
   message in replies.
4. Select Save.

When you change From in the composer, the signature changes with it.

## Invitations and dates in mail

A meeting invitation shows as a card above the message, with the time,
the place, the people invited and any clash with your calendar.

- Select Accept, Maybe or Decline. The event goes into your Hearth
  calendar and your answer goes back to the organiser from your mailbox.
- When the organiser changes the meeting, the card says "Updated
  invitation" and offers Update calendar.
- A cancelled meeting offers Remove from calendar.

![An invitation card with Accept, Maybe and Decline](../images/mail-invitation.png)

Other mail can mention a booking or an appointment. Hearth then offers
Add to calendar, and Join for a video meeting link; once the event is
there the button reads "In your calendar". A deadline in a message
("due by Friday") can become a task or a reminder (In your tasks, Remind
me).

## Searching mail

Type in Search mail above the conversation list and press Enter.
Hearth asks each mailbox's server and shows what matches the words. If
your organisation has search by meaning set up and it is on for you,
messages about the same thing are found even when they use other words;
those are marked "Found by meaning".

Select Similar messages in a message's More menu to list mail on the
same subject.

Mail also appears in Hearth's search box in the header
([Search](search.md)). To keep your mail out of search by meaning, turn
off Search by meaning in Mail settings, or the search of your mail in
Settings, Search.

## Mail settings

Select Mail settings at the foot of Mail's navigation.

- Mailboxes: colours, signing in again, Out of office and Rules where
  the server offers them, removing a mailbox.
- Writing: signatures, and the default font and size.
- Notifications: Desktop notifications for new mail. Your browser asks
  for permission the first time.
- Email links: Use Hearth makes Hearth open the mailto: links you click
  in your browser.
- Search by meaning: on or off for your mail, with each mailbox's
  progress.

### Out of office

1. In Mail settings, select Out of office next to the mailbox.
2. Turn on Out of office.
3. Choose the First day and Last day (or leave them empty), a Subject
   and the Message.
4. Select Save.

### Rules and blocked senders

Select Rules next to a mailbox to move mail automatically. A rule looks
at From, To or Cc, Subject or Mailing list, and moves what matches to a
folder. Tick Mark read to mark that mail read as well, and leave Also
the Inbox now ticked to apply a new rule to the mail already in the
Inbox.

Block sender in a message's More menu adds the sender to the mailbox's
Blocked senders, listed on the same page, where Unblock takes them off.
