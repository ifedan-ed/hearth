# Talk

Talk is chat and calls between the people in your organisation: direct
chats, groups, open conversations anyone can join, and voice and video
calls. Messages are encrypted on your device before they are sent, so
the server stores only sealed messages it cannot read.

Talk is in the launcher when your administrator has turned it on.

![Talk with the chat list and an open conversation](../images/talk-chat.png)

## Starting a chat

Select New above the chat list and choose:

- New chat: a direct chat with one person, or a group with several.
  Find people by name, add them and select Create. A group can have a
  name.
- New conversation: a conversation with a name, a description and a
  picture, that can start with nobody else in it. Add people later, or
  let people find it (see below).
- Browse conversations: the open conversations you may join. Select
  Join on one to take part.
- Note to self: a chat with only you in it, for notes and links.

Search chats above the list narrows the list to the chats that match.

### Open conversations

In a conversation's Chat details, Who can find it decides who sees it
in Browse conversations: Invited people only, Everyone in the
organisation, or A team. Under Link, select Make a link to get an
address any signed-in member can join by; New link replaces it and
Remove link ends it.

People who join a conversation read its history from before they
joined.

## Writing messages

Type in the message field and press Enter (or select Send). Messages
written while you are offline are sent when you are back online. Each
message shows "Sending" until it has left your device; if one says "Not
sent", select Retry.

- Emoji opens the emoji picker, with the ones you used recently first.
- GIFs and stickers opens GIPHY's GIFs and stickers, when your
  administrator has turned them on, and any sticker packs your
  organisation added. Its xkcd tab finds a comic by number or words;
  typing `/xkcd` and a number or words in the message does the same.
- React (on a message) adds an emoji reaction. Select the same reaction
  again to take it back.

Everyone in a chat sees when you are typing, and whether you are
Online, Away or when you were last seen. You can turn each of these off
in Settings, Talk.

### Threads

To answer one message without filling the chat, select Reply in thread
on it. The thread opens in a panel beside the chat (a page on a phone).
To start a thread with a title, select Add (the plus) in the composer,
then Create a thread.

Replies in a thread do not count towards the chat's unread messages.
Threads, at the top of the chat list, lists every thread you are in,
with its unread replies. A burst of replies brings one notification, not
one per message.

### Sending later

1. Write the message.
2. Select Send later (next to Send) and choose Later today, Tomorrow,
   Monday, or Custom time.

The message is sealed on your device when you write it and the server
sends it at that time, even if you close every browser. Scheduled
messages lists the messages waiting in a chat, where you can Edit, Change
time, Send now or Delete each one. Times follow your time zone in
Settings.

## Calls

Select Call for a voice call or Video call in the chat's header. The
others' Hearth rings on whatever screen they have open, with a browser
notification when the tab is in the background and a notification under
the bell. They select Answer or Decline.

![A video call with the call controls](../images/talk-call.png)

During a call you can:

- Mute and Unmute, Turn camera off and Turn camera on;
- Switch camera on a phone;
- Share screen from a computer, and Stop sharing;
- Raise hand and Lower hand;
- choose the microphone, camera and speaker under Devices;
- switch between Speaker view and Grid view;
- Minimise the call to keep it in a corner while you read other chats
  or use other apps, and Open the call to bring it back;
- Leave.

A call in progress shows in its chat with who is in it and a Join
button. Every call leaves a line in the chat: answered and for how
long, or missed.

The sound and pictures of a call are encrypted end to end. If someone
is taken out of the chat during a call, they leave the call too, and
the others carry on under a new key.

## A file's chat

Every file in Files can have its own chat. Select Chat in the file's
menu or its details, or in the bar of the Office editor. The chat is
listed in Talk under the file's name. Anyone who can read the file can
join it; someone who loses access to the file leaves its chat, and the
messages after that are sealed under a key they never get.

## The Copilot in a chat

The Copilot stays out of chats unless someone lets it in. In a direct
chat either person can turn it on in Chat details, Copilot; in a group,
the owner can. The chat's header then shows that the Copilot is in the
chat, for everyone.

Type `@Copilot` followed by a question, or "summarise", and the answer
appears in the chat. Only your device opens the recent messages (up to
50) and hands them over for that one question; nothing is kept. In a
chat the Copilot is not in, `@Copilot` sends nothing anywhere.

## Encryption and your devices

There are no keys or recovery phrases to manage. When you sign in on a
new device, your earlier messages open there too: by default Hearth
keeps a sealed copy of your key that your sign-in unlocks. If your
account has two-factor sign-in, you can turn on Require two-factor to
open messages in Settings, Talk.

Someone added to a group before they first opened Talk gets the keys
from the next member whose device is online; until then their chat says
"Waiting for a member to share the keys".

The encryption has not yet been reviewed by an outside party.

## Leaving and managing chats

Open Chat details from the chat's header to see the Members, rename a
group, change a conversation's picture or description, Add people, or
Leave. A group's owner can remove members with Remove.
