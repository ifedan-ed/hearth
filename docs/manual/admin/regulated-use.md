# Regulated use

Organisations that handle health records, client files or other protected
data often work under rules such as HIPAA in the United States, the GDPR
and national health-data laws in Europe, or Nigeria's NDPA. This page
lists the controls Hearth gives you and what your organisation still has
to do itself.

> Note: This page is not legal advice. Your compliance officer or lawyer
> decides what your rules require.

## Understanding certification

No law certifies software, and no software is "HIPAA certified".
Compliance is a property of how your organisation runs a system: the
agreements it signs, the risks it has assessed, how people are trained
and how the controls are used. Hearth provides controls; your
organisation makes them part of a compliant practice.

## What Hearth does

### Sign-in and access

- Two-factor sign-in required for everyone or chosen groups, with a
  grace period you set, by authenticator app or passkey
  ([Security policies](security-policies.md#requiring-two-factor-authentication)).
- Sign-out after a period without use and a longest session, with phone
  apps locking behind the device's own unlock instead
  ([Signing people out](security-policies.md#signing-people-out)).
- Sign-in through your organisation's identity provider, optionally as
  the only way in, with access ending when the provider disables someone,
  and accounts kept in step with your directory through SCIM
  ([Sign-in](signin.md)).
- Growing waits after wrong passwords and codes, per account, per device
  and per network.
- Remote wipe of a lost device by an admin or the person
  ([Users and groups](users.md#wiping-a-lost-device)).

### Encryption

- Connections over HTTPS only. Hearth refuses a plain http address other
  than localhost.
- Secrets in the database (two-factor secrets, mailbox and storage
  passwords, keys) sealed with the master key.
- End-to-end encrypted folders and links, which the server cannot read,
  by each person's choice, by default or required for chosen groups
  ([Encryption](encryption.md), [Encrypting new
  folders](security-policies.md#encrypting-new-folders)). They have no
  previews, search, Copilot or Office.
- Messages and calls in Talk's Encrypted chats are end-to-end encrypted.
- Encrypted backups ([Backups and restore](backups.md)).

### Sharing

- Public links off, or only with a password and an end date; no guests;
  no sharing with other servers
  ([Restricting sharing](security-policies.md#restricting-sharing)).
- Watermarks with the viewer's name and the time on PDFs and pictures
  seen through links or opened view only
  ([Adding watermarks](security-policies.md#adding-watermarks)).

### Records

- A tamper-evident audit log of sign-ins, security changes and admin
  actions, with daily anchors kept with the backups, a Verify check, and
  exports an auditor can check on their own ([Audit log](audit.md)).
- An audit of reads: who opened or downloaded which file, message,
  contact or event, for the groups you choose.
- Audit entries kept for as long as you set; six years with the
  regulated preset.
- A look back at an earlier day: a backup opened as a copy that nobody
  can change and that sends nothing, for audits and legal requests, with
  a record of who looked at what in it ([Looking back at an earlier
  day](backups.md#looking-back-at-an-earlier-day)).
- Logs without personal content: Hearth's own logs carry ids, never names
  of files, addresses, subjects, searches or text.

### Retention

- Deleted files and versions kept for a minimum number of days per group,
  and in spaces' libraries for their own retention days.
- Legal holds on people and spaces that stop every deletion for good, in
  Files, Mail and Talk ([Retention and legal holds](retention.md)).

### The Copilot

- The Copilot off for chosen groups, limited to models you choose,
  without web search, or kept out of mail, files, calendar or notes
  ([Restricting the Copilot](security-policies.md#restricting-the-copilot)).
- Every model call goes through your own LiteLLM, so you decide which
  provider sees what ([Copilot and LiteLLM](copilot.md)).

### The regulated preset

Administration > Security, Regulated preset sets the strict values of
most of the above for everyone in one step, and lists what it set
([Applying the regulated preset](security-policies.md#applying-the-regulated-preset)).

## What your organisation must do

### Signing agreements

Every company that stores or processes protected data for you must sign
an agreement with you: a business associate agreement (BAA) under HIPAA,
a data processing agreement (DPA) under the GDPR. With Hearth that can
include:

- the host of the server, or the data centre;
- the storage your backups go to;
- an outside mail relay, if Hearth's mail goes through one;
- every model provider the Copilot or the Office assistant uses.

> Warning: Many hosting companies do not sign BAAs. A HIPAA deployment
> runs on a host that does, or on your own hardware. For the Copilot,
> point LiteLLM at a provider that signs one, run a model on your own
> hardware, or switch the Copilot off for the people who handle protected
> data.

Sending mail through your own Hearth Mail, with no outside relay, avoids
one such company. It needs a clean server address with matching reverse
DNS, outbound port 25 open at your host, and SPF, DKIM and DMARC for your
domain ([Mailboxes and mail](mailboxes.md#configuring-outgoing-mail)).

### Assessing the risks

Write down what protected data you keep in Hearth, where it is stored,
who can reach it, and what could go wrong, and keep it up to date.
HIPAA's Security Rule requires one; the GDPR asks for a data protection
impact assessment for many kinds of processing.

### Setting people and policies

- Decide who gets an account, which groups they join, and how accounts
  end when people leave. With SCIM, your directory does most of this.
- Review access regularly: admins, group admins, the members of each
  group, shares and public links.
- Train people on what they may store, share and send.
- Write down what happens when a device is lost: who to tell, and who
  wipes it.
- Write down how a breach is reported, to whom and how quickly, in the
  time your law sets.
- Decide whether to audit reads, and tell your staff. It is personal data
  about them.

### Securing devices

Require screen locks and disk encryption on the phones and computers that
reach Hearth, and keep their systems up to date.

> Note: Hearth can wipe its own data from its apps, but a device that
> never connects again is protected only by its own lock and encryption.

### Securing the server

- Encrypt the server's disks (LUKS, or your provider's encryption).
- Keep the operating system, Docker and Hearth updated
  ([Upgrades](upgrades.md)).
- Limit and log who can reach the server's shell, the database and the
  master key.
- Keep the master key and the backup's restore kit offline, apart from
  the server.
- Run the backups, keep them encrypted, and test a restore regularly.
  Hearth's own backup runs a restore test each week
  ([Backups and restore](backups.md)).
- Watch the server and the audit log ([Monitoring](monitoring.md)), and
  run `hearth audit verify` on a schedule.

### Switching the controls on

The controls only help when they are switched on. At the least, for the
people who handle protected data: require two-factor sign-in, set a
sign-out time, choose your encryption and sharing policies, decide on the
audit of reads, set audit and file retention, and decide what the Copilot
may reach.
