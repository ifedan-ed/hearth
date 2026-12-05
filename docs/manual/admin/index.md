# Administration guide

This guide is for the people who install and run Hearth. It covers
setting up the server and its services, managing accounts and sign-in,
choosing the organisation's policies, and keeping the data safe.

Most day-to-day work is done under Administration, which you open from
the account menu. The rest is settings in the server's environment and
the `hearth` command, run inside the container.

1. [Installing and updating](install.md): requirements, building the image, Docker Compose, the reverse proxy.
2. [Configuration reference](configuration.md): every setting, with its default.
3. [Users and groups](users.md): accounts, guests, groups, invitations, quotas and wiping lost devices.
4. [Sign-in](signin.md): Hearth accounts, OpenID Connect, Microsoft Entra ID, SAML and SCIM.
5. [Security policies](security-policies.md): each organisation policy and how they combine.
6. [Mailboxes and mail](mailboxes.md): Hearth's outgoing mail, mailboxes for new members, the mail policy.
7. [Storage](storage.md): where files are kept, limits on uploads from links and archives, and external storage.
8. [Encryption](encryption.md): what each kind of encryption protects, and the master key.
9. [Backups and restore](backups.md): the server's backup, restore tests and restoring.
10. [Audit log](audit.md): the log, the audit of reads, exports and verification.
11. [Retention and legal holds](retention.md): keeping deleted files and holding people and spaces.
12. [Office](office.md): Hearth Office for Word, Excel and PowerPoint files.
13. [Typst](typst.md): the Typst engine, its package mirror and fonts for everyone.
14. [Signing](signing.md): the disclosure, archive timestamps, keeping records and a remote signing service.
15. [Calls](calls.md): LiveKit for calls in Talk.
16. [Virus scan](virus-scan.md): ClamAV and what happens to infected files.
17. [Search and text recognition](search.md): the search index, search by meaning and OCR.
18. [Copilot and LiteLLM](copilot.md): models, the Copilot's settings and the AI policy.
19. [Comment moderation](comments.md): checking comments under Spaces' pages with a model, and reviewing held ones.
20. [Passwords](passwords.md): Vaultwarden behind Passwords.
21. [Monitoring](monitoring.md): health checks, metrics, logs and error reports.
22. [The native apps](apps.md): the phone and desktop apps, and the Get the apps page.
23. [Upgrades and migrations](upgrades.md): moving to a new version and what migrations do.
24. [Troubleshooting](troubleshooting.md): common problems and where to look.
25. [Regulated use](regulated-use.md): what Hearth does for HIPAA, GDPR and similar rules, and what you must do.
