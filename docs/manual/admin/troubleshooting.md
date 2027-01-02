# Troubleshooting

This page lists common problems with a Hearth server and how to solve
them. Start with three things; most problems show in one of them:

- the container's log: `docker compose logs hearth --tail 200`;
- the answer of `/readyz`;
- Administration > Jobs.

## Hearth does not start

Hearth checks every setting before it starts and stops with all the
mistakes at once, one per line, after `hearth:`. For example:

```
hearth: STORAGE must be set to local or s3
PUBLIC_URL must be https (http only for localhost)
MASTER_KEY_FILE: cannot read /run/hearth/master.key: permission denied
```

Common messages:

| Message | What to do |
| --- | --- |
| `X must be set` | a required setting is missing: add it |
| `PUBLIC_URL must be an address like https://hearth.example.com (no path)` | give the origin only, without a path or a trailing part |
| `PUBLIC_URL must be https (http only for localhost)` | use https; plain http works only on localhost |
| `MASTER_KEY_FILE: cannot read ...` | the file is missing or not readable by user 65532 |
| `MASTER_KEY_FILE must hold 32 bytes as 64 hex characters or base64 (e.g. openssl rand -hex 32)` | the file has the wrong content; make it with `openssl rand -hex 32` |
| `... must be a whole number from A to B (it is "...")` | a number outside its range; see the [configuration reference](configuration.md) |
| `MAIL_SMTP_TLS=none is only for a relay on localhost` | use `tls` (port 465) or `starttls` (port 587) for a remote mail server |
| `TALK_SEALED_COPY_DEFAULT: true or false, with TALK=true` | add `TALK_SEALED_COPY_DEFAULT` when Talk is on ([Talk and calls](calls.md)) |
| `OCR_MODELS_DIR: required with OCR_HELPER` | set both, or neither |
| `TYPST_FONTS: the bundled fonts' folder, required with TYPST_ENGINE` | set both, or neither |
| `... the jail program is found beside Hearth's binary ...` | the engines need `hearth-jail` next to `/hearth`; use the image as built, do not copy the binary out alone |

> Note: Settings that come in groups (`MAIL_*`, `LITELLM_*`, `QDRANT_*`,
> `CALLS_LIVEKIT_*`, `VAULTWARDEN_*`, the APNs settings) are all or
> nothing: one of them set makes the others required.

With Docker Compose, a compose file that names a variable missing from
`.env` with `${X:?...}` stops before Hearth runs at all. To see the
problem, run:

```sh
docker compose config
```

## /readyz says "not ready"

`/readyz` names what does not answer:

- `postgres`: the database is down, or `DATABASE_URL` is wrong. Check
  `docker compose logs hearth-postgres`. If Postgres refuses connections,
  its `max_connections` is too low for the pools of all Hearth containers
  (each takes `DATABASE_MAX_CONNS`, 20 by default, plus about five).
- `valkey`: Valkey is down, or the password in `VALKEY_URL` does not
  match Valkey's `requirepass`.
- `storage`: the file store cannot be read: a missing mount, wrong
  owner (it must be 65532), or the S3 endpoint or keys.
- `events`: no Hearth process is subscribed to the live events in
  Valkey. It follows a Valkey problem. Hearth subscribes again every
  second until Valkey answers, then ends the open event streams, so
  browsers and apps reconnect and read again what they show. Restart
  Hearth only if the state stays after Valkey is back.
- `draining`: Hearth is shutting down. It answers this during a restart.

## Everyone has the same address in the audit log

Every sign-in, audit entry and signing record shows the proxy's address
instead of the visitor's. `TRUSTED_PROXIES` does not include the address
the proxy connects from.

1. Find the gateway of each Docker network the Hearth container is on:

   ```sh
   docker network inspect $(docker inspect $(docker compose ps -q hearth) -f '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}') -f '{{.Name}} {{range .IPAM.Config}}{{.Gateway}}{{end}}'
   ```

2. List all of them in `TRUSTED_PROXIES`, comma-separated.
3. Restart Hearth.

> Note: A network added to the container later needs its gateway added
> too. This also matters for the sign-in limit: without it every visitor
> shares one network count, and one person's wrong passwords slow
> everyone down.

## Mail does not go out

Invitations, guests' codes and the weekly summary need outgoing mail.

- "Sending mail is not set up on this server": the `MAIL_*` settings are
  not set ([configuration](configuration.md#mail_smtp_host)).
- "The mail could not be sent": Hearth reached no answer, or the server
  refused. The log has the error. Check the port and `MAIL_SMTP_TLS`
  (`tls` for 465, `starttls` for 587), the user name, and the password
  file.
- An address the mail server refuses for good (a 5xx answer of 550 or
  above to the recipient) is not tried again. When the server is away, or
  answers "try again later" (4xx), Hearth tries calendar invitations,
  booking and signing mail, and messages scheduled in Mail again for
  about a day. Administration > Jobs lists what failed.
- Mail is sent but not received: check the sending domain's SPF, DKIM
  and DMARC records with your mail provider, and that `MAIL_FROM` is an
  address the SMTP server may send as.

> Note: Invitations are never mailed to placeholder addresses or to an
> address that already has an account.

## Office documents do not open

Look at Administration > Office, or run `hearth office show`.

- "The engine's discovery could not be read": Hearth cannot reach the
  engine at Hearth Office: address for Hearth's server. Check that the
  engine's container is healthy (it takes up to two minutes to start)
  and on the same Docker network.
- The editor stays blank in the browser: the browser cannot load the
  engine's address for browsers. Open that address directly; check its
  certificate and that your proxy passes WebSockets.
- "Requests from this address are refused": the engine's requests to
  Hearth come from a network not in Allowed engine networks. Add the
  Docker network both are on.
- "Office is not available to you": the person is not in a group under
  Who may use Office.
- "This file could not be converted to PDF": the engine failed on the
  file, or `OFFICE_JWT_SECRET` does not match the engine's `JWT_SECRET`.

## The virus scanner is not answering

Administration > Virus scan shows Not answering, and admins get a notice.

- During a signature reload (about half a minute) or a restart (about
  40 seconds) this is normal; it clears by itself.
- After that, check `docker compose logs hearth-clamav`. clamd needs
  about 5 GB of memory; when it is killed for lack of memory, raise the
  container's limit.
- In the mode Before accepting, uploads are refused while clamd is down
  ("uploads refused"). Switch to In the background for the time being
  if people cannot wait; files uploaded meanwhile are checked later.
- Large uploads fail with a timeout: raise `CLAMAV_TIMEOUT_SECONDS`, and
  check that clamd's `StreamMaxLength` is not below Largest file to
  scan.

## Sync apps list everything again after a restore

That is intended. When Hearth notices that its database was put back
from a backup, it gives every storage a new sync epoch, and every sync
app compares its folders with the server once, instead of trusting ids
the restored database no longer knows. Nothing is deleted on either side
by this.

Hearth notices by comparing the database with the value in
`SYNC_LINEAGE_DIR` (or, on Kubernetes, the ConfigMap
`SYNC_RESTORE_GUARD_CONFIGMAP`).

> Warning: If you restored the database by hand and also copied an old
> `SYNC_LINEAGE_DIR` back (or restored the ConfigMap), Hearth cannot tell. Run `hearth sync
> new-epoch` yourself, and never back up or restore that folder.

To see the sync feed's storages and the files still waiting for a
content hash, run:

```sh
docker compose exec -T hearth /hearth sync status
```

## A file or folder answers "not finished yet"

A file operation that stopped half way (the server died, the storage
failed, or someone changed the files on the disk in the middle of it) is
finished by Hearth within a minute. While it cannot be, its file or
folder answers 503 and the log names `hearth sync intents`. To see those
operations and why they stopped, run:

```sh
docker compose exec -T hearth /hearth sync intents
```

- If something stands in its way (for example a folder made by hand where
  the operation was moving from), take it away, then finish it:
  `hearth sync settle --intent ID`.
- To give the operation up instead, first put the files back where
  Hearth's records say they are (the `from` or `full` path in its body,
  inside the storage folder), then run
  `hearth sync settle --intent ID --drop`.

## The log speaks of PDF processes

Hearth reads and draws PDFs in processes of its own, listed as
`hearth pdf-process`. They end by themselves after five minutes without
work. Two lines in the log tell that something is missing; PDFs work
either way:

| Line | Meaning |
| --- | --- |
| `PDFs are read in a process without the jail` | `hearth-jail` is missing, the kernel has no Landlock, or the temporary folder cannot be written; the rest of the line says which |
| `PDFium is compiled by every PDF process for itself` | the temporary folder (`SCRATCH_DIR`) cannot be written or is full, so the first PDF after a pause takes about a second longer |

A PDF that needs more than 1.5 GB of memory to be read gets no thumbnail
and no text; the other PDFs are not touched by it.

## Background work is slow or stuck

Administration > Jobs shows what is waiting, running and failed.

- Jobs waiting for a long time while the server is busy: background
  lanes wait while memory is above `JOBS_PAUSE_MEMORY_PERCENT` (80) or
  processors above `JOBS_PAUSE_CPU_PERCENT` (90). Give the server or the
  jobs container more room, or let the night window catch up.
- A failed job shows its last error. Retry runs it again once the cause
  is fixed.
- Search shows nothing for new files: the index follows changes within
  seconds; check Administration > Search index for Not indexed and the
  reason.

## People cannot sign in

- "Too many tries. Try again later.": the waits after wrong passwords.
  They end by themselves; an administrator can reset a person's password
  or two-factor in Administration > Users.
- Everyone is refused at once: check `TRUSTED_PROXIES` (above), since
  without it all visitors share one network's count
  (`SIGNIN_FAILURES_PER_IP`, 300 wrong tries in `SIGNIN_WINDOW_MINUTES`).
- Passkeys fail after a change of address: passkeys belong to the
  address in `PUBLIC_URL`. A new address needs new passkeys.
- Passkeys work in the browser but not in the phone apps: run
  `hearth passkeys check` ([Passkeys in the apps](apps.md#passkeys-in-the-apps)).
- Sign-in through the organisation fails: see [Sign-in](signin.md).

## The Copilot stops before answering

The Copilot always gives an answer, even when a question takes all of
its steps or its time; Continue under the answer carries it on
([Copilot and AI features](copilot.md#how-the-copilot-answers-long-questions)).
If people see no answer at all:

- check that LiteLLM answers and that the default model is listed in
  Administration > Copilot;
- check the log for the request's `rid` (below).

## Finding one request

Every response carries `X-Request-Id`. When someone reports an error, ask
for the time (or the id from the browser's network panel), then search
the log for it: every line of that request carries the same `rid`, and
the "request failed" line has the cause.
