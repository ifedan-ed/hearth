# Users and groups

You manage accounts, groups and invitations under Administration, which
you open from the account menu (your picture in the header). Every change
you make here is recorded in the [audit log](audit.md).

Users lists fifty accounts at a time, with Previous and Next under the
list. To find someone, type part of their name, username or email address
in Search users: it looks through every account.

Hearth has four kinds of account:

- Members are the people of your organisation. They have their own
  files, mail, calendar and the rest, and can share.
- Admins are members who can open Administration.
- Group admins are members who may invite people into the groups they
  manage. They see Administration with the Invitations section only.
- Guests are people from outside. They sign in with a code mailed to
  their address, never a password, see only what is shared with them,
  and cannot share on, sync or use the Copilot.

> Note: Hearth asks for your password again before admin actions and
> security changes ("Confirm your password"). If you have a passkey, Use
> a passkey confirms instead of the password. The confirmation lasts 30
> minutes by default (`CONFIRM_MINUTES`). If you signed in through your
> organisation's provider and have no Hearth password, the dialog offers
> "Confirm with" and the provider's name instead; after a Kerberos
> sign-in, Confirm with Kerberos.

## Inviting people

An invitation is the usual way to add someone. The person chooses their
own username and password, so you never have to pass a password on.

1. Go to Administration > Invitations and select Invite.
2. Type the person's email address and, if you like, their name.
3. Tick the groups they should join.
4. Under Valid for, choose 1, 3, 7, 14 or 30 days. The default is 7.
5. Select Send.

![The Invite dialog in Administration, Invitations.](../images/admin-invite.png)

The person receives a mail with a link that works once. When they open
it, they choose a username and a password and arrive signed in. If a
security policy requires two-factor sign-in for them, they set it up
straight away, with no grace period.

If Mailboxes are switched on, the new member also gets a Hearth Mail
mailbox when they accept ([Mailboxes and mail](mailboxes.md#creating-a-mailbox-for-every-member)).

> Note: A group admin can invite only into their own groups, and each
> invitation must name at least one of them.

### Resending or revoking an invitation

Open invitations are listed with their groups and when they end. Use the
row's menu to:

- Resend: send a new link, valid for the same number of days from now.
  The old link stops working.
- Revoke: withdraw the invitation.

### What invitations refuse

- Inviting needs outgoing mail ([Mailboxes and mail](mailboxes.md#configuring-outgoing-mail)).
  Without it, Hearth refuses with "Sending mail is not set up".
- An address that already has a member's account is refused, and nothing
  is mailed to it. A guest's address can be invited: accepting makes the
  guest a member ([Making a guest a member](#making-a-guest-a-member)).
- Addresses that cannot receive mail (placeholders such as
  `user@example.com`) are refused.
- Every link that cannot be used reads the same to the visitor: "This
  invitation can no longer be used".

The link's secret is after `#` in the address, so it never reaches
server or proxy logs. Hearth keeps only a hash of it.

## Adding people by email

Add people by email when they should have an account straight away, for
example people moving from another server. Each address gets an account
with no password, and an email with a link to set one.

1. Go to Administration > Users and select Add by email.
2. Type or paste the addresses, separated by commas, spaces or new
   lines. You can add up to 200 at a time.
3. Tick the groups they join, if any, and select Add.
4. Check the list: Added, Has an account or Not an address is shown for
   each address. Select Done.

The username is made from the part of the address before the @. The link
in the email works once, for 7 days. After that, the person selects
Forgot password on the sign-in page to get a new one.

> Note: Unlike an invitation, the account exists at once: you can share
> with it and add it to groups before the person has signed in.

## Approving new accounts

When [Creating accounts](signin.md#letting-people-create-accounts) is
set to Needs approval, people who confirmed their email address wait in
Administration > Users under Waiting for approval. Every administrator
gets a notification under the bell, on their phones, and by email to the
address on their account.

Each request shows the name, username and address, "Passkey" when the
person chose one instead of a password, and the plan when a sign-up hook
set one.

- Select Approve to make the account, in the default groups. The person
  gets an email and signs in with the password or passkey they chose.
- Select Decline to remove the request. No email is sent.

Until you answer, the person is told their account is waiting when they
sign in.

A request that nobody answers is removed after 30 days.

## Creating an account by hand

Create an account by hand when the person cannot receive mail, or for a
service account.

1. Go to Administration > Users and select New user.
2. Type a username (letters, digits and `. _ @ -`, starting with a letter
   or digit), and optionally a display name and an email address.
3. A strong password is filled in for you. Select the key button for a
   new one, or type your own of at least eight characters.
4. Under Account, choose Member or Guest. For a member, tick Admin to make
   them an administrator.
5. Tick their groups and select Create.
6. Copy the username and password from the "User created" dialog, pass
   them on safely, and select Done.

To create an account from the command line, run (the password is read
from standard input):

```sh
docker compose exec -T hearth /hearth user create --username <username> \
  --email <address> --display-name "<name>" < password.txt
```

Add `--admin` for an administrator or `--guest` for a guest.

## Choosing the folders new accounts start with

Every new member's files start with a few empty folders at the top:
Documents, Photos, Music and Videos, unless you change the list. They
are made once, when the account is made, whichever way that happens: by
hand, by email, from the command line, an invitation accepted, a
sign-up, or a first sign-in through your organisation's provider or the
directory. They are ordinary folders: the person can rename or delete
them, and a deleted one never comes back. Accounts that already exist
get nothing when you change the list, and guests never get them.

To change the list:

1. Open Administration > Files.
2. Under Folders for new accounts, change a name, select Add folder for
   another (up to 20), or select Remove (the bin) beside one.
3. Select Save.

Remove every folder and save for none. A name can be used once, in any
mix of capitals, and Copilot and Notebooks are refused: the Copilot and
Notes keep folders of those names.

Photos is the folder the Photos app and phone backups use, so a new
account's photos go there; the Copilot's uploads, Mail attachments,
Forms and References make their own folders the first time they need
them. Listing one of those names is allowed: the app then uses the
folder already there.

Where a [security policy](security-policies.md#encrypting-new-folders) requires new folders
to be end-to-end encrypted, no folders are made, since the server cannot
make them for the person.

From the command line:

```sh
docker compose exec hearth /hearth new-account-folders set Documents Photos
docker compose exec hearth /hearth new-account-folders set --none
docker compose exec hearth /hearth new-account-folders show
```

## Adding guests

A guest account is made when someone shares with an outside address, or
when you create one with Account set to Guest (above).

A guest who has not signed in for 180 days is switched off, and whoever
shared with them is told. `GUEST_IDLE_DAYS` sets the number of days; 0
turns this off. Sharing with them again switches them back on. A guest an
admin disabled or deleted stays so: sharing with that address is refused
until an admin enables the account.

## Making a guest a member

A guest who becomes a member keeps the same account: what was shared with
them, their comments, chats and signature requests stay. They get what
any new member gets, and never admin rights. There are three ways.

To do it yourself:

1. Go to Administration > Users and select the guest.
2. Select Make member.

The person gets an email with a link to set their password, which works
once, for 7 days. Their username is made from the part of their address
before the @. They are signed out wherever they were signed in as a
guest.

> Note: This needs outgoing mail, and a guest whose account has an address
> and is not disabled.

Or [invite](#inviting-people) the guest's address: when they accept, they
choose a username and a password and join the groups you ticked.

Or let guests do it themselves: see
[Letting guests get a full account](signin.md#letting-guests-get-a-full-account).

The [audit log](audit.md) records each of these.

## Managing an account

Go to Administration > Users. Type in Search users to find someone by
name, username or address. Each row shows when the person last signed in
and their badges: Admin, Guest, Disabled and 2FA (two-factor sign-in set
up). Select a person to open their dialog.

![A user's dialog in Administration, Users.](../images/admin-user.png)

### Disabling and enabling an account

Turn on Disabled to stop someone signing in by any means. Their sessions
and sync devices end at once, and with Hearth Mail their mail programs
are refused at once too, but nothing of theirs is deleted. Turn
Disabled off again to let them back in.

> Note: You cannot disable yourself or the last admin. An account linked
> to your organisation's provider can also be disabled by the provider
> ([Sign-in](signin.md#ending-access)).

### Granting admin rights

Turn Admin on or off. Guests cannot be admins.

### Changing groups

Tick or untick the groups the person belongs to.

> Note: Groups that follow your provider's claims are set again at the
> person's next sign-in ([Sign-in](signin.md#mapping-groups-from-the-provider)).

### Setting a quota

A quota limits how much a person's own files may take. Three settings
can give someone a quota, and the first that applies wins:

1. Their own quota, set here. It always wins, even when it is smaller
   than their groups' or the default.
2. Their groups' quotas ([Managing groups](#managing-groups)). In several
   groups, they get the largest.
3. The default quota ([Setting the default quota](#setting-the-default-quota)).

With none of these, there is no limit.

Next to Quota, choose:

- the first choice, which names what applies without a quota of their
  own: "Group Staff: 50 GB", "Default: 10 GB" or "No limit";
- Own, then type a limit in GB;
- No limit, so that neither a group nor the default limits them. It is
  offered when a group or the default would.

Select Save. The line shows how much the person uses now.

The Users list shows each person's quota and where it comes from: "50 GB
· group Staff", "10 GB · default" or "3 GB · own". People with no limit
show none.

A quota covers the person's own files. A space's libraries have quotas of
their own ([Managing spaces](#managing-spaces)), and a mailbox's quota is
set under Administration > Mailboxes ([Mailboxes and mail](mailboxes.md)).

### Setting the longest meeting

Longest meeting is how long the meetings a person organises may last.
It is picked as a quota is: their own, then the largest of their
groups', then the site's
([Limiting how long meetings last](meetings.md#limiting-how-long-meetings-last)).

Next to Longest meeting, choose what applies without one of their own,
or Own and type the minutes, or No limit. Select Save.

### Setting the default quota

The default quota applies to everyone without a quota of their own or
from a group, existing accounts and new ones alike.

1. Go to Administration > Users.
2. Type a limit in GB next to Default quota. Leave it empty for none.
3. Select Save.

### Resetting a password

1. Next to Password, select Reset. A new random password is shown.
2. Copy it and select Set password.
3. Pass it on safely. The person can change it in Settings > Password.

To let the person choose the password themselves, select Mail a link
instead. Hearth sends a link to the account's email address that works
once, for 7 days. The button is shown for members with an email address.

### Resetting two-factor authentication

When someone has lost every second factor, select Reset next to
Two-factor and confirm. Their authenticator app, passkeys and backup
codes are removed. If a policy requires two-factor for them, their next
sign-in goes straight to the setup step, with no grace period.

> Warning: This is the only way back for a person who lost their second
> factor. Check who is asking before you do it.

### Clearing sign-in waits

When someone is held back after wrong passwords or codes ("Too many
tries. Wait ..."), select Clear next to Sign-in waits. Their waits end
at once, on every device. Their password, sessions and app passwords
stay as they are. The audit log records who cleared them.

### Wiping a lost device

Select Wipe next to Devices when a person's phone or laptop is lost or
stolen. Hearth then:

- ends every session: browsers, the phone and desktop apps, web views;
- removes every sync device and app password;
- marks the apps' sessions as wiped, so an app that connects again with
  its old sign-in deletes Hearth's data on the device before anything
  else.

People can do the same for themselves under Settings > Sessions, with
Wipe all my devices.

> Note: A device that never comes online again is protected only by its
> own encryption and screen lock.

### Deleting an account

Select Delete user and confirm. This removes the account with its files,
versions, previews, trash, shares and sessions.

> Warning: Deleting an account cannot be undone, except while it is
> kept for a retention policy (below).

- If a [security policy](retention.md#keeping-deleted-files-longer)
  keeps the person's deleted files, the account is disabled and marked
  Deleted instead, with everything in it, and removed once that many days
  have passed. Until then, Undo in the account's details gives it back.
- You cannot delete yourself, or the last admin.
- An account under a [legal hold](retention.md#placing-a-legal-hold-on-people)
  cannot be deleted until the hold is released. Neither can the only
  member of a team whose space is under one.
- If Mailboxes are on, the person's Hearth Mail mailbox is locked at once
  and deleted after the number of days set there. Their mail programs
  are refused at once.
- Their place in spaces, on Deck boards and cards and in Talk meetings
  goes with them. A Talk group they alone owned passes to the member who
  has been in it longest; a chat nobody else is in is deleted with its
  bots, unless someone under a legal hold wrote in it.
- A team they alone owned passes to its longest-serving admin, or else its
  longest-serving member. A disabled account takes over only when nobody
  else is left, and a guest never does. Deleting a group
  or a team removes its place in spaces and on boards the same way.

To delete an account from the command line, run:

```sh
docker compose exec hearth /hearth user delete --username <username>
```

Add `--now` to delete it at once even within a policy's kept days (for
example a test account); a legal hold still refuses it.

## Managing groups

Groups collect people for sharing, security policies, invitations and
mapping from your organisation's directory.

To create a group, go to Administration > Groups, type a Group name and
select Create.

You add people to a group from their user dialog (above), from an
invitation, or through your directory
([SCIM](signin.md#provisioning-accounts-with-scim)).

Select a group to open it. There you can:

- rename it: type the new name and select Rename;
- give it a storage quota: type a limit in GB next to Quota (GB) and
  select Save. Leave it empty for none. Members without a quota of their
  own get the largest quota of their groups
  ([Setting a quota](#setting-a-quota));
- limit how long its members' meetings last: type the minutes under
  Longest meeting (minutes) and select Save. Leave it empty for none
  ([Setting the longest meeting](#setting-the-longest-meeting));
- see its members, and turn on Group admin for the people who may invite
  into it;
- delete it with Delete group. The people stay; only the group goes.

> Note: Groups are an admin's tool. People also make teams of their own
> in Hearth; those are separate from groups.

## Managing spaces

Administration > Spaces lists every space with its managers and its
libraries' size and quota. Open a space to set its libraries' quotas, add
a manager (for a space whose managers have left), or delete a space that
belongs to no team.

A member who opens a link to a space they are not in can ask to join it.
The request goes to the space's managers, who answer it on the space's
Members page; administrators are not asked. Hearth gives the same answer
whether the space exists or not, and accepts 20 requests a day from one
person. In the HTTP API these are the operations space-join,
space-join-requests and space-join-decide; space-set-up-plan lists what a
template would add to a space.
