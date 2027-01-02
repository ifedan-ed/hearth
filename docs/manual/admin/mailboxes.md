# Mailboxes and mail

Mail touches Hearth in four ways, each set up on its own:

- outgoing mail from Hearth itself: invitations, guests' sign-in codes,
  emailed two-factor codes, calendar invitations to outside people,
  signing requests, booking confirmations and the weekly summary;
- a Hearth Mail mailbox made for every member (Administration >
  Mailboxes, Members);
- the day-to-day administration of Hearth Mail itself: its domains,
  mailboxes, group mailboxes and mailing lists (Administration >
  Mailboxes);
- the mailboxes people connect in Mail, and the policy that limits them.

Mail itself stays on the mail servers. Hearth keeps only how to reach
each mailbox, with passwords and tokens sealed by the master key.

## Configuring outgoing mail

Hearth sends its own mail through an SMTP server you name. Set all of
these settings, or none:

| Setting | Example | Notes |
| --- | --- | --- |
| `MAIL_SMTP_HOST` | `smtp.example.org` | |
| `MAIL_SMTP_PORT` | `587` | 465 for tls, 587 for starttls |
| `MAIL_SMTP_TLS` | `starttls` | `tls`, `starttls`, or `none` (only for a relay on localhost) |
| `MAIL_SMTP_USERNAME` | `noreply@example.org` | leave empty for a relay without login |
| `MAIL_SMTP_PASSWORD_FILE` | `/run/hearth/smtp-password` | a file holding the password; needs the username. Mount it, and give it to Hearth's user ([how](quick-start.md#writing-the-compose-file)) |
| `MAIL_FROM` | `noreply@example.org` | a plain address |
| `MAIL_FROM_NAME` | `Hearth Suite` | the sender's name (default `Hearth Suite`) |

Restart Hearth after changing them.

> Note: Without outgoing mail, inviting people, guests and emailed codes
> are not available.

Administration > Mail server shows these settings as Hearth uses them,
each with the setting it comes from, and whether a password is set (never
the password). Set in says where they are read from: Hearth's
environment variables, however your deployment sets them (a `.env` file,
the compose file or a Kubernetes secret), and the password from the file
`MAIL_SMTP_PASSWORD_FILE` names. You cannot change them there: a change
means editing the settings and restarting Hearth. To check them:

1. Open Administration > Mail server.
2. In Send test mail to, keep your own address or type another.
3. Select Send test mail.

Hearth sends a short message and shows what the mail server answered:
Sent with its last reply (for example `250 2.0.0 Ok: queued as 4F2B1`),
or Refused with the step, the code and the server's words (for example
`mail: auth: 535 5.7.8 authentication failed`). Mailboxes and Mail
policy at the foot of the page open the other mail settings.

Hearth never sends to placeholder addresses (those in the reserved
example domains, such as `example.com`, and in `.invalid`, `.local` and
similar), nor to accounts that have only a placeholder address.

> Note: If your rules require it (HIPAA, for example), every company your
> mail passes through must sign an agreement with you. Sending through
> your own Hearth Mail, with no outside relay, avoids one such company. It
> needs a clean server address with matching reverse DNS, outbound port 25
> open at your host, and SPF, DKIM and DMARC for your domain.

## Creating a mailbox for every member

With Hearth Mail, the suite's mail server, Hearth can make a mailbox for
each new member and connect it as their own mailbox in Mail.

### Connecting Hearth Mail

[Hearth Mail](mail-server.md) has the whole installation: the private
channel every sign-in needs, the server, and its backup. The key its
setup answers with is the one to use here.

For a mail server that was set up another way, make an API key for an account that holds the
administrators' role. Hearth's administrators are the mail server's
administrators: with that key Hearth manages every mailbox of its
domains, whatever role the mailbox's own account holds, and runs the
server's domains, group mailboxes and mailing lists. Then set:

- `MAIL_PROVISION_URL`: the mail server's address, such as
  `https://mail.example.org` (the origin only, no path);
- `MAIL_PROVISION_TOKEN_FILE`: a file holding that API key.

> Note: The mail server lets nobody change an account that may do more
> than they may. With a key of a lesser role, a mailbox whose account is
> an administrator on the mail server cannot be assigned or linked:
> Hearth says "The mail server refused Hearth's key for this mailbox".
> Give the key's account the administrators' role.

Restart Hearth. Administration > Mailboxes then reads "Hearth Mail
connected". Without the settings it reads "Hearth Mail not connected" and
cannot be switched on.

### Switching on mailboxes for members

1. Go to Administration > Mailboxes, Members.
2. Type the Domain the mail server hosts, such as `example.org`.
3. Under Address, choose the pattern for new addresses: first.last,
   firstlast, flast, first or username.
4. Under For, choose Everyone, or one group: then only that group's
   members get a mailbox.
5. Optionally set a Quota (GB) for each mailbox. Leave it empty to use
   the mail server's own.
6. Set Keep a deleted member's mail (days).
7. Turn on A mailbox for every new member.
8. To bring in the members you already have and the mailboxes already
   on the domain too, also turn on Bring in existing members and
   mailboxes (see [Keeping the mail server in
   step](#keeping-the-mail-server-in-step)). It can only be on beside A
   mailbox for every new member.
9. Select Save. Hearth checks that the mail server hosts the domain.

![Administration, Mailboxes.](../images/admin-mailboxes.png)

From then on Hearth makes a mailbox for each new member (guests get
none), at the first free address of the pattern, with a random password
and the quota, and connects it as the person's own mailbox in Mail. This
happens when an invitation is accepted, when someone's own account from
the sign-in page is ready (Creating accounts), and when someone signs in
through your organisation's provider for the first time. Accounts you
make yourself (New user, Add by email) get none at once. With Bring in
existing members and mailboxes on, it also happens at each check (see
below) for everyone else, including the members you had before. Names without the
letters a to z (in Arabic script, for example) use the username instead.

The line under the switch counts the active mailboxes and those kept
after their owner's account was deleted.

> Note: Taking someone out of the group does not remove their mailbox.
> A mailbox goes only when its member's account is deleted.

### Keeping the mail server in step

With Bring in existing members and mailboxes on, every night, and a few
seconds after a change (a name or email address, a group's members,
these settings), Hearth compares its people with the mail server's list
of mailboxes on the domain and brings the mail server in step. While it
is off, Hearth changes nothing on the mail server except making new
members' mailboxes:

- a member without a mailbox gets one;
- a mailbox that was on the mail server before you switched this on is
  linked to its member when its address is exactly the address of the
  mailbox already connected as their own in Mail, or else exactly their
  email address in Hearth. An address that is the own mailbox in Mail
  of two people (guests included), or an email address that is someone
  else's own mailbox, links nobody: it is listed as Address in doubt
  until you change one of them. Its password and mail stay as they are,
  and it keeps the quota it has. If the member has no mailbox of their
  own in Mail yet (and the For setting includes them), Hearth connects it
  there by itself, with a sign-in of its own. Hearth never links by a
  name that only looks alike. Each link is listed under Last check and written to
  the audit log;
- each mailbox carries its member's name;
- each mailbox has the quota of the settings, or its member's own quota
  if you set one (see [Changing one member's
  mailbox](#changing-one-members-mailbox));
- a mailbox deleted on the mail server is made again, empty, under its
  address;
- a member who has a mailbox from Hearth but no mailbox of their own in
  Mail gets it connected again: to give someone another mailbox of
  their own, connect that one instead of only removing Hearth's;
- the mailbox of a deleted account that was not kept at the time is
  locked at once and kept for the days you set, but never less than 7
  days (also when the days are 0), then deleted.

Only mailboxes on the domain of the settings are compared. After you
change the domain, the mailboxes on the old one stay as they are, and
new mailboxes are made on the new one.

Mailboxes on the domain that belong to no member are never changed.
Last check counts them in a sentence, such as "8 mailboxes on the mail
server have no Hearth account", and the Mailboxes tab lists each with
the badge No Hearth account and Assign (see [Giving a person several
mailboxes](#giving-a-person-several-mailboxes)). The mailboxes you have
assigned to people are kept theirs by the check: it never renames them
or changes their quota, and it connects one again in its person's Mail
if it is not.

Hearth marks each mailbox it makes or links with this Hearth's own
identity. A mailbox that another Hearth marked (listed as Another
Hearth), or that carries an older mark this Hearth has no record of
(listed as Old mark), is never linked, locked or deleted from here, and
no mailbox is made beside an Old mark for the same member, also not
when they arrive. A mailbox Hearth made for someone but had not yet
recorded is taken back as theirs with the quota it has, kept as their
own quota even when it differs from the settings' only because the
settings changed since.

Last check, under the settings, shows when the last check ran and what it
did. Select Check now to run one.

| Line | Meaning |
|---|---|
| Mailboxes | Members' mailboxes on the domain |
| Made, Linked | Mailboxes made, and existing ones linked to their member |
| Linked (with an address) | Each mailbox this check linked, and to whom |
| Names, Quotas | Names and quotas put back in step |
| Addresses | Mailboxes whose address changed on the mail server; Hearth followed |
| Kept | Mailboxes of deleted accounts, now locked and kept |
| Renames offered | Members whose name changed (see below) |
| Not done | Why the check changed nothing |
| Taken, Refused, Missing, No person | A mailbox the check could not bring in step, with its address |
| Address in doubt | An email address that is another member's own mailbox: linked to nobody, and no mailbox made for the member with that email |
| Another Hearth, Old mark | A mailbox marked by another Hearth, or with an old mark this Hearth has no record of: left as it is |
| Not connected | A linked mailbox Hearth could not connect in its member's Mail; tried again at the next check |

> Warning: The check changes nothing when the mail server's answer looks
> wrong: an incomplete list (Incomplete listing), or more than two
> mailboxes and more than a tenth of them gone from the mail server (Too
> many missing) or left without a person (Too many without a person).
> Admins get a notification. Nothing is made or kept until the mail
> server lists its mailboxes again: look at the mail server first (a
> restore that is still running, a domain removed by mistake), then
> select Check now.

### Keeping people's mail passwords

A mailbox that was on the mail server before Hearth linked it has a
password its member already uses in their mail programs. When it is
linked, Hearth asks the mail server for that password, as the mail
server stores it (a one-way hash, never the password itself), and keeps
it as one of the member's Mail app passwords, named Mail. It opens that
mailbox only, and goes with the mailbox when you move it to another
person. Their mail programs go on signing in with the password they
have, while Hearth Mail checks every sign-in with Hearth. The same
happens when you assign a mailbox to a person. The member sees it
in Settings, App passwords, and can revoke it like any other; a revoked
one is not brought back.

Only passwords the mail server stores as Argon2id (its own way for every
password set on it) are kept. Mailboxes Hearth made itself are not asked
about: their password is Hearth's own. Mail passwords, under the
settings, shows how many were kept, how many wait, and each member whose
password was not kept, with why. Select Import now to run it at once,
for example for members linked before this Hearth version; a member
whose password was not kept is asked about again each time.

| Line | Meaning |
|---|---|
| Imported | Mailboxes whose password is kept as their owner's Mail app password |
| Waiting | Linked or assigned mailboxes not asked about yet |
| Not Argon2id | The mail server stores the password another way |
| Second factor, Address limits, Expired, Expires, Several passwords | The password has a one-time code, works only from some addresses, has ended, has an end date, or the mailbox has more than one: an app password cannot keep that |
| No password | The mailbox has no password of its own |
| Refused | The mail server would not answer for the mailbox (it no longer carries this member's mark) |

Members listed here make a Mail app password in Settings, App passwords,
and put it into their mail programs: Hearth Mail takes only Hearth app
passwords, so the old password of a mailbox listed here no longer
works.

### Giving a person several mailboxes

A person can own any number of mailboxes of the mail server: their own,
and others you assign to them, such as a shop's address or an address
they had before. Each mailbox belongs to one person or to nobody.

To assign a mailbox:

1. Open the Mailboxes tab and choose the domain. A sentence above the
   list counts the mailboxes that have no Hearth account.
2. Select Assign on the mailbox, or select the mailbox.
3. Under Hearth account, choose the person.
4. Select Assign.

You are not asked for the mailbox's password. The mailbox is the
person's at once:

- it appears in their Mail with its folders, and they are not asked for
  a password;
- it is offered in their phone profile;
- the password it had on the mail server keeps working in the mail
  programs already set up with it, as a Mail app password of the person
  that opens this mailbox only (see [Keeping people's mail
  passwords](#keeping-peoples-mail-passwords));
- the person's own Mail app passwords open it too, and they can make
  one for this mailbox alone in Settings > App passwords.

The row then shows the person's name. A mailbox you assigned keeps its
own Name and quota.

To move a mailbox to another person, select it, choose the other person
under Hearth account and select Move. It leaves the first person's Mail
and phone profiles, the app passwords they made for it stop opening it,
and the password it had on the mail server goes with it.

Hearth asks Hearth Mail to end existing sign-ins when you transfer or
unassign a mailbox. If the mail server is unavailable, Hearth retries
while it may still remember a sign-in, for up to five minutes. A
password the mailbox already had can still open it after a transfer.
If the previous owner knew it, have the new owner revoke the imported
password in Settings > App passwords and set up their devices with
new app passwords.

To leave a mailbox without a Hearth account, choose None and select
Unassign. It stays on the mail server with its mail.
If the account was disabled, the mailbox stays shut until you give it a
new password.

> Warning: Nobody can sign in to a mailbox that has no Hearth account,
> until you assign it again: Hearth Mail takes only Hearth app
> passwords.

When you make a mailbox (New mailbox), Hearth account assigns it in the
same step.

To bring several mailboxes together under one person from the server,
for example mailboxes that each had an account of their own, run:

```sh
docker compose exec hearth /hearth mail move --to <username> <address> <address>
```

Without `--apply` it changes nothing and prints one line per mailbox
saying what would happen. Add `--apply` to move them. An account left
without a mailbox can then be deleted in Users: a mailbox moved away
first is no longer that account's, so it is neither locked nor deleted.

### Changing one member's mailbox

1. Open the Mailboxes tab and choose the domain.
2. Select the member's mailbox. It shows the person's name.
3. Change the Quota (GB) or the Aliases and select Save. A quota changed
   here is this member's own and stays when the settings' quota changes;
   set it to the settings' quota to follow the settings again. Saving
   with only the aliases changed leaves the quota following the
   settings.

The Name is the person's name in Hearth and cannot be changed here.

### Renaming a mailbox

When a member's name changes, their address stays as it is. The check
counts them under Renames offered, and their mailbox offers the address
the pattern now gives.

1. Open the Mailboxes tab and select the mailbox.
2. Under Address, check the new address, or type another.
3. Select Rename.

The old address stays on the mailbox as an alias, so mail sent to it
still arrives and the person can still send from it. The person's Mail
follows by itself. If the new address is taken, nothing changes.

> Note: Mail programs set up with the old address keep signing in with
> it.

### Mail in phone profiles

The phone profile (from the Hearth app, or from Settings > App passwords
on the web) adds each person's Hearth Mail mailboxes to the iPhone's Mail
app as Exchange accounts, besides contacts and calendars. Every mailbox
the person has in Mail that lives on Hearth Mail and signs in with a
password is offered and ticked, the mailboxes they own first; a profile
carries at most 20. Every mailbox the person owns is offered and signs
in with the profile's own Hearth password, and a mailbox they do not own
is not offered (assign it to them instead). Revoking the profile's
Hearth app password ends all of them.

This is on by default. To switch it off, turn off Mail in phone profiles
under Administration > Mailboxes, Members, and select Save. Profiles
then carry contacts and calendars only.

> Note: When you upgrade to the version that made it on by default, a
> server whose switch was off is turned on, unless the audit log shows an
> admin once saved it on: then the off was a choice and stays. If your
> audit log was trimmed since, check the switch after the upgrade.

### Mail of a disabled member

When you disable an account, nobody can sign in to the mailboxes it owns
any more, from a phone or a mail program either. Mail still arrives in
them. When you enable the account again, its phones and mail programs go
on with the passwords they have, and its Mail on the web connects by
itself.

If the mail server does not let Hearth shut a mailbox, Hearth revokes the
passwords of the person's phone profiles for it instead. After you enable
the account, the phone then needs a new profile.

> Note: An account that was disabled before you upgraded to the version
> that does this stays as it was. To shut its mailboxes, enable it and
> disable it again.

### Removing a member's mailbox

When you delete an account, every mailbox it owns is locked at once (a
new password nobody knows, its other sign-ins removed) and deleted with
its mail after the number of days you set. To keep one, move it to
another person first (see [Giving a person several
mailboxes](#giving-a-person-several-mailboxes)).

> Note: If the person is under a [legal
> hold](retention.md#placing-a-legal-hold-on-people), the mail server is
> told to hold their mailbox too.

### Connecting a mailbox by hand

A mailbox of your own mail server is assigned in Administration (see
[Giving a person several mailboxes](#giving-a-person-several-mailboxes)).
For a mailbox on another mail server that should be a person's own,
connect it from the server. The password is
read from standard input. Run:

```sh
docker compose exec -T hearth /hearth mail native set --username <username> \
  --address https://mail.example.org --login <address> < password.txt
```

To disconnect it, run:

```sh
docker compose exec hearth /hearth mail native remove --username <username>
```

The mail stays on the server.

A person's own mailbox is listed first in Mail and is the default sender.
Only an admin can remove it.

## Running Hearth Mail from Hearth

With Hearth Mail connected, Administration > Mailboxes has the tabs
Domains, Mailboxes, Groups, Lists, Limits, Outgoing mail, Spam and
Mail flow beside Members. Everything there is read from and written to the mail server as
you work: Hearth keeps no copy of it. The mail server's other settings
(TLS, how often the queue is tried) are not in Hearth; see [The mail server's other
settings](#the-mail-servers-other-settings).

> Note: Hearth looks after the mailboxes it relies on. A member's
> mailbox, and one kept after a member was deleted, are marked with the
> member's name or Kept: you can change their quota, aliases and address, but not their
> password, and they are not deleted here (delete the member in Users
> instead). The account of Hearth's own API key is marked Hearth and is
> left alone too. A domain those mailboxes are on cannot be switched off
> or removed.

When you delete a mailbox here, anyone who had it in Mail sees it as
Removed from the mail server, and Hearth stops checking it for new mail.

### Adding a domain

1. Open the Domains tab.
2. Type the Domain, such as `example.org`, and select Add.
3. Select the domain to see its state and the DNS records it needs.
4. Add the records at your DNS provider. Each value has a copy button;
   Copy zone file copies all of them for a provider that imports a zone
   file.

The list shows each domain's DKIM signing (automatic or manual) and DNS
(automatic or manual). For automatic DNS, a badge shows whether the
records are published, pending, or failed; the domain's page shows the
server's reason for a failure.

### Publishing DNS records automatically

The mail server can add a domain's records at your DNS provider itself
and keep them current.

1. Open the Domains tab.
2. Under DNS providers, choose the Provider, type a Name for the account
   and its API Token, and select Connect. For Cloudflare, make the token
   with permission to edit the zone's DNS.
3. Select the domain, and under DNS publishing choose the account.

To go back to adding records by hand, choose Manual. Nothing is deleted
at the provider and mail keeps flowing: the domain's page lists the
records the server published under Kept by hand, and they are yours to
keep or change. To remove an account, first set every domain that uses
it to Manual, then select its Remove button. An account is not removed
while a removed domain's records are still being taken out through it.

> Note: The token is kept on the mail server only. Hearth never shows it
> again; to change it, remove the account and connect it again.

Providers that need more than one token are set up in the mail server's
own console.

To stop the server taking mail for a domain, turn off Enabled. To remove
a domain, first delete its mailboxes, group mailboxes and mailing lists,
then select Remove domain. The question lists what happens to its DNS
records:

- Removed from DNS: the domain publishes automatically, and the records
  the server published are taken out of the zone after the domain is
  gone. Only those values are removed; anything else at the same names
  stays, and so does a record someone changed since.
- Left in DNS: the domain's DNS is manual, so every record stays. Delete
  them at your provider if you no longer need them.

If the records change while the question is open (a publish finishes),
removing is refused and the question shows them as they are now. A mail
server that keeps no list of what it published only asks whether to
remove the domain; nothing it published is removed.

If the provider refuses the removal (a revoked token, for example), the
domain is listed under DNS removals with the reason and the records left
in the zone. Select Try again once the provider takes the account again,
or select Dismiss and delete the records by hand.

### Managing mailboxes

1. Open the Mailboxes tab and choose the Domain.
2. Select New mailbox, type the Address, Name and Password, optionally a
   Quota (GB) and the Hearth account it belongs to, and select Make.

Select a mailbox to change its Name, Quota (GB) and Aliases, and select
Save. An alias is another address the mailbox receives mail at. People
can also send from an alias: it appears in From when they write a
message in Mail.

To give a mailbox a new password, type it in New password and select
Set. Its app passwords keep working. To delete a mailbox and all its
mail, select Delete mailbox.

### Managing group mailboxes

A group mailbox is shared by its members.

1. Open the Groups tab and select New group mailbox.
2. Type the Address and Name, optionally a Quota (GB), and select Make.
3. Select the group mailbox, add Members by their address, and select
   Save.

With `MAIL_GROUP_MAILBOXES=true`, each member finds the group mailbox in
Mail, after their own mailbox. They open it with their own sign-in: there
is no password for the group. A member you add sees it at once, and a
member you remove loses it at once.

Every member can read, move and delete the group's mail, make folders
and send from the group's address. There is no read-only membership.
Whether a message is read or starred is the same for every member.

Mail sent from a group mailbox comes from the group's address. Hearth
names the member who sent it in the message's Sender header, with their
name and address in Hearth, and refuses a message in Hearth's Mail that
names anyone else or nobody. The mail server itself does not check the
Sender header, so a member using a mail program can write any. It
records each send in its audit log with the member's name. It does not
record who read, starred or moved a message.

> Note: Members can also open the group mailbox in any mail program, with
> their own login. Its folders are under "Shared Folders", followed by the
> group's address.

### Managing mailing lists

Mail to a mailing list goes to each of its recipients, on this server or
elsewhere.

1. Open the Lists tab and select New mailing list.
2. Type the Address and Name, add Recipients, and select Make.

Select a list to change its Name, Aliases and Recipients.

### Setting the sending limits

The Limits tab is the one place to change how much the mail server lets
people send:

- Recipients a day: how many recipients one mailbox may send to in a day.
- Recipients per message.
- Largest attachment (MB): the most attachments one message may carry.
  It can't be set below `MAIL_LINK_THRESHOLD_MB`, the size above which
  Hearth sends files as links.
- Messages per SMTP connection.

1. Open the Limits tab. The values are read from the mail server; one it
   does not give shows as Unavailable.
2. Change the values and select Save. If you last confirmed your password
   a while ago, Hearth asks for it first.

The new limits apply at once. A field left Unavailable is not changed.

### Sending people's mail through a relay

Hearth Mail delivers people's mail straight to each recipient's mail
server. It can hand it to an SMTP relay instead: Amazon SES, Mailgun,
Brevo, or a server of your hosting provider. Use one when outbound port
25 is closed at your host, or when your server's address has no
reputation of its own yet. Mail between mailboxes on your own server
never goes through the relay.

Hearth's own mail (invitations, codes) has its own settings: see
[Configuring outgoing mail](#configuring-outgoing-mail).

1. At the relay's provider, get the SMTP details: the server's name, the
   port, and a user name and password made for SMTP.
2. At the provider, add your mail domain and verify it. The provider names
   the DNS records to add for that; add them at your DNS provider.
3. Allow the relay in your domain's SPF record: add the provider's
   include to the one you have. For example,
   `v=spf1 mx -all` becomes `v=spf1 mx include:amazonses.com -all` for
   Amazon SES. A domain has one SPF record; never add a second.
4. In Administration > Mailboxes, open the Outgoing mail tab.
5. Under People's mail goes, choose Through a relay.
6. If the mail server hosts several domains, choose under For whose mail
   the relay takes: All domains, or Chosen domains, then tick them. The
   others' mail goes directly.
7. Type the Server, choose the Security and check the Port: 587 for
   STARTTLS, 465 for TLS. Type the User name and Password, or leave both
   empty for a relay without a login.
8. Select Test connection. Hearth connects from its own server, checks
   the relay's certificate and signs in, and sends nothing. It says
   Connected and signed in, or what went wrong.
9. Select Save. It applies at once. If you last confirmed your password a
   while ago, Hearth asks for it first.
10. In Mail, send a message to an address outside your server, for
    example a Gmail account. In Gmail, open Show original: SPF, DKIM and
    DMARC should each read PASS.

Verify every domain whose mail goes through the relay at the provider,
and add the include to each one's SPF record.

DMARC passes because Hearth Mail signs each message with your domain's
DKIM key before it goes to the relay, and the relay passes the
signature on. Keep your domain's DKIM record published (see [Adding a
domain](#adding-a-domain)). If the provider rewrites the sender's return
address to its own, SPF passes for the provider's domain and DKIM is
what DMARC counts; most providers can use a return address on your
domain, which they call a custom MAIL FROM or bounce domain.

> Note: On a domain whose DNS records the mail server publishes itself,
> it writes its own SPF record again whenever it publishes. Set DNS
> publishing to Manual for the domain before you add the include (see
> [Publishing DNS records
> automatically](#publishing-dns-records-automatically)).

The password is kept on the mail server and never shown again. Leave
Password empty to keep the saved one; if you change the Server, type it
again. Test connection without a password typed checks the connection
only.

The relay must offer TLS with a valid certificate: mail and password are
never sent to it unencrypted. A message the relay refuses comes back to
its sender with the relay's reason.

To use different relays for different domains, select Add relay and
choose each one's domains. A domain goes through one relay; one relay can
take All other domains. The domain that counts is the sender's: a message
from `sales@shop.example.org` goes the way of `shop.example.org`. Remove
takes a relay out; its domains then go through the relay for all other
domains, or directly.

To deliver directly again, choose Directly and select Save. The mail
server's routing is then its default, and the relays and their passwords
are removed from it.

If someone changed the mail server's routing through its management API,
the tab reads Set by hand on the mail server and lists the rules. They
stay as they are unless you select Replace and save.

### Forwarding a mailbox

1. Open the Mailboxes tab and select the mailbox.
2. Type the address under Forward to: here or anywhere else.
3. Switch Keep a copy here on or off, and select Forward.

Mail that arrives from now on goes to that address. Mail marked as spam is
not forwarded; it stays in the mailbox's Junk folder. Stop forwarding ends
it. The list marks the mailbox Forwarded, and its owner sees in Mail >
Settings where you forward it.

> Note: An older Hearth Mail cannot forward a mailbox: Forward to is then
> not shown. Update it to have it.

### Taking mail to unknown addresses

Hearth Mail refuses mail to an address that does not exist. To take it
instead:

1. Open the Domains tab and select the domain.
2. Under Mail to unknown addresses, choose the mailbox that gets it.

Such a mailbox receives much spam. Choose Refused to go back.

### Setting how strict the spam filter is

1. Open the Spam tab.
2. Under Spam filter, choose Strict, Normal, Lenient or Off. Strict puts
   more mail in Junk, Lenient less.
3. Under Blocked for everyone, add an address or a domain whose mail
   nobody here is to get. The mail server refuses it.
4. Under Never spam, add one whose mail is always to reach the Inbox. It
   counts only when the message proves to come from there (DMARC or SPF),
   since anyone can write any sender on a message.

People block senders for themselves in Mail > Settings, Rules.

### Putting deleted mail back

Mail deleted for good (emptied from Trash, or removed after its days
there) can be kept on the mail server for a while. This is off until you
switch it on:

1. Open the Limits tab and switch on Keep deleted mail to put back.
2. Set the Days, 30 at first.

Only mail deleted from then on is kept. It counts towards the mailbox's
quota while it is kept.

To put mail back:

1. Open the Mailboxes tab, select the mailbox, then Deleted mail.
2. Select Put back beside a message, or Put all back.

The messages return to the folders they were in. You see who each was
from, when it came and when it was deleted; its subject only in your own
mailbox. Opening the list is written to the audit log.

### Knowing when mail stops

Every minute Hearth asks the mail server how it is. Every administrator
gets a notification and a mail when:

- Hearth Mail has not answered for a few minutes;
- a message has waited more than two hours to go out;
- far more messages than usual are waiting;
- Hearth Mail's certificate ends within two weeks and was not renewed;
- its database does not answer, it does not listen on one of its ports, or
  its storage reports errors.

You are told once when the trouble begins and once when it is over. The
mail goes through Hearth's own outgoing mail (see [Configuring outgoing
mail](#configuring-outgoing-mail)), so it reaches you while Hearth Mail
is away.

> Note: If Hearth's outgoing mail goes through this same mail server, or
> your own address is on it, the notification may be all you get while it
> is away. Set `MAIL_SMTP_HOST` to another server, and give one
> administrator an address elsewhere.

The Mail flow tab shows on top what is wrong now. To stop the messages,
switch off Tell administrators when mail stops.

![The Mail flow tab: the alarm's switch, and a message that waits with the reason](../images/admin-mail-flow.png)

### Seeing the mail that waits

1. Open the Mail flow tab. Waiting lists the messages that have not gone
   out, the oldest first, each with its recipient, its sender and why it
   waits, in the other server's words.
2. Select a message to see every recipient, how often it was tried, and
   when the server tries again and gives up.
3. Select Try now to deliver it at once, or Cancel message to take it out
   of the queue. The sender is not told of a cancelled message.

Goes out later marks a message its sender scheduled.

### Finding out what happened to a message

1. Open the Mail flow tab and select Messages.
2. Type the Address of the sender or a recipient, or a domain, and choose
   the Day.
3. Select Search. Each message says Delivered, Marked as spam, Waiting,
   Refused, or No result.
4. Select one to see each step, with what the other server answered.

No recipient marks mail that was turned away before it named one.

The mail server keeps these records for two weeks (30 days on one set up
before December 2026). They show addresses,
times and results, never a subject or a text, and every search is written
to the audit log.

### Checking that others accept your mail

1. Open the Mail flow tab and select Domain check.
2. Choose the domain and select Check now.

Each point says Good, Could be better, Wrong or Not known: the mail server
others are sent to (MX), who may send for the domain (SPF), the signature
(DKIM), the policy (DMARC), the server's reverse name and certificate,
encrypted delivery (MTA-STS), the names mail programs ask for their
settings, and nine common block lists. Under a point that is wrong stand
the DNS records to set, each with a copy button. The reverse name is set
by whoever gave you the server's address, not at your DNS provider.

The DNS records are looked up anew at each press. The mail server looks
at its own address, its certificate and the block lists at most every ten
minutes; the time under the list says when it last did.

![The domain check: each point with its verdict, and the record to set](../images/admin-mail-check.png)

### Letting a blocked address in

The mail server shuts out a network address for a while when it guesses
passwords, writes to many unknown addresses or looks for weak spots.
Sometimes that hits an office where one phone has an old password.

1. Open the Mail flow tab and select Blocked.
2. Find the address. It says why it is blocked and until when.
3. Select Let in to end the block, or Always allow for an address that is
   never to be blocked.

Always allowed lists those addresses; you can add one, or a network such
as `192.0.2.0/24`. Hearth's own address belongs on it: leave it there.

### The mail server's other settings

Hearth Mail has no admin console. Its other settings (TLS, how often the
queue is tried) are changed through its management API with the
administrator API key, as Hearth Mail's own documentation describes.

## Limiting the mailboxes people add

People can add other mailboxes beside their own: Gmail, Microsoft 365,
and any IMAP or JMAP server. The Other mailboxes rule in a [security
policy](security-policies.md#limiting-other-mailboxes) can allow any,
only those on domains you list, or none but their own.

A mailbox the policy does not allow is refused when added, and one added
before is switched off without deleting anything on its server.

> Note: Mail is read in the web app. The Hearth phone and desktop apps
> have no Mail; on a phone, people use the browser or the device's own
> mail app (through ActiveSync, where your mail server offers it).

## Allowing Gmail and Microsoft sign-in pages

People can connect a Gmail mailbox with an app password without any of
this: in their Google account, with 2-Step Verification on, they make an
app password (Security, App passwords) and type it in Hearth instead of
their usual password. To let them use Google's or Microsoft's own
sign-in page instead, register an OAuth client with each and give
Hearth its details. Outlook.com and most Microsoft 365 mailboxes no
longer take app passwords for IMAP, so Microsoft mailboxes need the
Microsoft client.

The redirect address for both is your Hearth's address followed by
`/api/v1/mail/oauth/callback`, for example
`https://hearth.example.org/api/v1/mail/oauth/callback`. It must match
exactly, with https and without a slash at the end.

### Registering a Google client

1. In the Google Cloud console (console.cloud.google.com), create a
   project, or choose one.
2. Open Google Auth Platform. Under Branding, give the app a name,
   a support address and a developer contact address, and add your
   Hearth's domain under Authorised domains.
3. Under Audience, choose External for Gmail accounts (Internal only
   lets in accounts of your own Google Workspace).
4. Under Data Access, add the scopes `https://mail.google.com/`,
   `openid` and `.../auth/userinfo.email`.
5. Under Clients, create a client of type Web application. Add the
   redirect address above under Authorised redirect URIs. No JavaScript
   origins are needed.
6. Copy the Client ID and the Client secret.
7. Set `MAIL_GOOGLE_CLIENT_ID` to the client ID and
   `MAIL_GOOGLE_CLIENT_SECRET_FILE` to a file holding the secret, then
   restart Hearth.

> Note: `https://mail.google.com/` is one of Google's restricted
> scopes. While the app's publishing status is Testing, only the test
> users you list under Audience can sign in, and Google ends their
> sign-in after 7 days, so they must sign in again in Mail. Published
> without Google's verification, up to 100 people can sign in after a
> warning that the app is not verified. More than that needs Google's
> verification and security assessment.

### Registering a Microsoft client

1. In the Microsoft Entra admin centre (entra.microsoft.com), open App
   registrations and select New registration.
2. Give it a name. Under Supported account types, choose Accounts in
   any organisational directory and personal Microsoft accounts:
   Hearth signs in through Microsoft's common address, for Outlook.com
   and Microsoft 365 mailboxes alike.
3. Under Redirect URI, choose the platform Web and type the redirect
   address above. Select Register.
4. Copy the Application (client) ID from the Overview page.
5. Under Certificates and secrets, add a client secret and copy its
   Value (not its Secret ID) at once: it is shown only then. A secret
   ends after at most 24 months; make a new one before then.
6. Under API permissions, add the delegated permissions
   `IMAP.AccessAsUser.All` and `SMTP.Send` (Office 365 Exchange Online,
   under APIs my organisation uses) and `offline_access`, `openid` and
   `email` (Microsoft Graph). If Office 365 Exchange Online is not
   listed, skip it: Hearth asks for those two by name when someone signs
   in.
7. Set `MAIL_MICROSOFT_CLIENT_ID` to the client ID and
   `MAIL_MICROSOFT_CLIENT_SECRET_FILE` to a file holding the secret,
   then restart Hearth.

> Note: A Microsoft 365 organisation may need its administrator to
> consent to the app the first time, and to allow authenticated SMTP
> for the mailbox (Exchange admin centre, the mailbox, Manage email apps)
> before Hearth can send from it.

## Other mail settings

- `MAIL_LINK_THRESHOLD_MB` (default 10): attachments larger than this are
  sent as share links.
- `MAIL_PRIVATE_SERVERS` (default empty): the mail servers on your own
  network that mailboxes may be on, by host name or address, separated
  by commas.
- `MAIL_ALLOW_PRIVATE_SERVERS` (default false): lets mailboxes live on
  private or loopback addresses.
- `MAIL_GROUP_MAILBOXES` (default false): shows members the group
  mailboxes of their mail server in Mail.

Hearth connects mailboxes only to servers on the internet, so that an
address someone types cannot make it reach into your network (private,
local and private network addresses are refused). If your mail server is on the
same private network as Hearth, name it in `MAIL_PRIVATE_SERVERS`
exactly as people type it when they add a mailbox:

```
MAIL_PRIVATE_SERVERS=mail.internal.example.org
```

Only the hosts listed are reached there. TLS is required as for any
other server.

> Warning: Leave `MAIL_ALLOW_PRIVATE_SERVERS` off in production. It is for
> tests on one machine.

All mail settings are in the [configuration reference](configuration.md).
