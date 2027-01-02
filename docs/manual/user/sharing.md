# Sharing

You can share files and folders. Possible targets are:

- people, groups and teams in your organisation;
- people outside your organisation, by their email address;
- people on other Hearth or compatible servers;
- anyone who has a public link, with a password and an end date if you
  want them.

A share never gives more than you have yourself: if you can only view a
folder, you cannot let someone else edit it. An item cannot be shared
with its owner.

> Note: Some options may not be available, depending on your
> organisation's settings.

## Sharing with people and groups

1. Open the item's details and its Sharing section. With one item
   selected, Share does the same.
2. In Share with, start typing a name, an email address or a group. Pick
   the person, group or team from the list.
3. The share starts as Can view. Use the list next to the name to change
   it to Can edit.

![The Sharing section with one person and one link.](../images/sharing-panel.png)

The person sees the item under Shared > With you, and gets a
notification.

### Choosing a role

- Can view: open and download.
- Can edit: also change, add and delete (for a folder, its contents).
- Custom appears when the rights were set some other way, for example
  from the desktop and phone sync apps.

Under More for a person there is May share on. With it ticked, they may
share the item with others, never with more rights than they have. What
they share, also by link or with another server, lasts as long as their
own access: when they leave the group or team, leave the share, or you
move the file out of the folder, the people they shared it with lose it
too. It works again if they get access again, but not after you press Stop
sharing or lower their role: that ends what they shared on (or lowers it
too), and they would have to share it again.

### Stopping a share

Click Stop sharing with that person (the cross on the row).

### Seeing who can reach an item

The Sharing section lists everyone who can reach the item and why: the
owner, its own shares, shares of a folder above it ("Through Projects"),
and the members of a space ("Through the space Marketing").

On your own item you can also change or stop what others shared on from
it ("Shared by Bob"). It never gives more than they have themselves.

> Note: Only the shares made on the item itself can be changed there.

## Sharing with people outside your organisation

Type a full email address in Share with and pick it. If the address has
no account, Hearth makes it a guest and mails them what you shared.

Guests sign in with a code sent to that address; they have no password.
A guest sees only what is shared with them, cannot share anything
themselves, and is switched off after a long time without signing in. A
guest can become a member and keep what was shared with them
([Getting started](getting-started.md#getting-a-full-account)).

> Note: Your organisation may turn guests off. The address is then not
> offered.

## Sharing with another server

To share with someone on another Hearth or compatible server, type their
address there in Share with, `name@server`, for example
`ana@cloud.example.org`, and pick the line that says Other server. Hearth
asks that server first, so the line comes a moment after you stop typing.
It does not come for a plain mail address, or when that server does not
answer.

If your administrator has connected the other server, you can type the
person's name instead. People there are listed with their address, for
example "Ana Sousa, ana@cloud.example.org".

### Inviting someone on another server

An invitation puts you in each other's contacts. After that you find each
other by name in Share with, and in Talk's New chat, and a chat between you
is not asked for first. People on OpenCloud and ownCloud Infinite Scale can
share with you, and you with them, only after an invitation.

1. Go to Settings > Other servers and select Invite.
2. Copy the link and send it to the person, for example by mail.
3. They open it, type their own server's address and select Continue. Their
   server opens, where they accept.

You get a notification when they have accepted. A link is good for one
person and 30 days. To take it back, select Delete invitation beside it.

If their server has no page for invitations, a Code appears. They paste it
where their server asks for an invitation.

If someone sends you an invitation:

- A link: open it, type your Hearth server's address, and select Accept on
  the page that opens.
- A code, or a link that asks for nothing: go to Settings > Other servers,
  select Accept, paste it, then select Accept.

To remove someone from your contacts, select Remove beside their name
under People. Someone you chat with stays there. What you share with each
other stays shared.

### Accepting what another server offers

When someone on another server shares with you, you get a notification.
Select it, or go to Files > Shared > With you. The offer is at the top,
with the address of the person who sent it.

- Accept puts the item among your files and lists it under With you.
  Select its name to open it.
- Decline removes the offer.

To give up an accepted item, choose Leave share beside it under With
you, or from its menu in your files.

## Using what others share with you

In Files > Shared > With you, select the file or folder name to open
it. Can view lets you read the file without changing the original.

By default, new shares also appear among your own files. To choose
which shares to add, turn off Add shares to My files automatically
in Settings > Files. Existing items stay where they are. Turning it
back on adds any waiting shares.

You can still open a share under With you before adding it. Search,
Recent and the Copilot can find it too. Select Add to My files to
include it in your files and on your synced devices. If a name is
already taken, Hearth adds a number, for example "Team (2)". Select
Open in the confirmation to go to the item.

Something shared with you more than once, for example by name and with
your group, is one item, with the most that any of the shares allows.

To stop seeing something shared with you, choose Leave share from its
menu in your files. The owner's copy is not touched.

## Creating a public link

1. In the Sharing section, click Create link.
2. Click Copy beside the link's address, and send it.

Each link has its own settings:

- Access: Can view, Can edit, or for folders Upload only. A link to a
  notebook or to one of its sections is always Can view (see
  [Notes](notes.md#links-to-a-notebook)).
- Expires: an end date. Click No expiry to remove it.
- Password: click Add, type the password and click Set. Change replaces
  it and Remove takes it off.
- More options for the link (the button beside Delete link):
  - Hide download: visitors can view but not download or print. A PDF has
    no Print button, and an Office document opens without download, export
    and print.
  - Download limit: how many full downloads are allowed (viewing in the
    page does not count). After the last one the link stops working, and a
    document somebody has open through it is saved and closed for them.
  - Label: a name for the link, so you can tell several apart.
  - Send link by mail: mails the link's address to someone. It is the
    same link, so its password, end date and limit hold for them too, and
    deleting it ends it. The mail says when a password is needed, but not
    the password: give them that yourself.

Hide download, Download limit, Label and Send link by mail are set on the
web only, not in the phone apps.

A link marked "Mail to" and an address was made for that address alone.
Delete link ends it like any other.

A visitor with a password-protected link types the password once per
browser. Wrong guesses are slowed down, as on the sign-in page, for the
network they come from only, so someone guessing elsewhere does not make
the people you sent the link to wait. After 100 wrong guesses in all, a
link takes no password from anyone for a day.

### Deleting a link

Click Delete link. The link stops working at once.

### Collecting files with an upload-only link

A folder's link with Access set to Upload only works as a drop box.
Visitors open the link and select Choose files; each file shows Done
when it is in. They cannot see what is in the folder, and their uploads
never replace files already there: a file with a name already taken
arrives as, for example, "report (2).pdf".

### Rules your organisation can set

Your organisation can require a password and an end date for every link,
limit how far ahead the end date may be, or turn public links off. When
a password is required, the Sharing section asks for the Link password
before it makes the link.

> Warning: Links made before public links were turned off stop working
> while the rule is in place.

## Watermarks

Your organisation can mark files that are seen but not owned. When this
is on:

- PDFs and pictures opened through a public link carry the link and the
  time.
- PDFs and pictures you can only view (shared with you as Can view, or
  in a space you only read) carry your name, your email address and the
  time, also when you download them.
- Office documents you can only view open in a secure view with the same
  mark.

> Note: Files in end-to-end encrypted folders are never marked, because
> Hearth cannot read them. Files copied by the sync apps or over WebDAV
> are the stored files, without a mark.

## Commenting on shared files

The Comments section of a file's details is shared by everyone who can
see the file. See [Adding comments](files.md#adding-comments).

## Sharing encrypted folders

End-to-end encrypted folders are shared with people only, not with
groups, teams or plain links. See [Encrypted
folders](encrypted-folders.md).
