# Speed benchmarks

Hearth measured on fixed data, on this server, with throwaway copies
only: nothing here reads or changes a live server, mail server or
mailbox. Results and the method of each go in docs/performance.md, raw
numbers in docs/bench/.

## Files, contacts, calendar

The data: scripts/bench/contacts.py (1000 vCards), scripts/bench/calendar-ics.py
(335 events), and a folder of files in BENCH_DATA. The browser side is in
web/bench (compare.spec.ts, contacts.spec.ts, calendar.spec.ts).

## Two builds of Hearth side by side

For a change's cost in speed: two revisions on the same machine, at the
same time, with the same account and folders (Big200, Big5000).

    eval "$(scripts/bench/builds.sh up f8ddf49 .)"   # "." is this checkout as it is
    cd web && BENCH_OUT=../docs/bench/<date>-builds.jsonl \
      npx playwright test -c bench/playwright.config.ts bench/builds.spec.ts
    scripts/bench/builds.sh down                     # stops both, removes everything

The spec opens the dashboard and both folders in each build in turn (the
order swapped every round), and prints medians of usable, done, requests
and bytes. Run it when the server is quiet; the load changes the numbers
more than most changes do.

## Mail

Hearth's mail on one test mailbox.

    scripts/bench/mail.sh up             # mail server, 302 messages
    . /srv/hearth-bench/mail/env

Start Hearth behind Caddy as for the other benchmarks, add test1's mailbox
($MAIL_TEST_JMAP_URL with its password from $MAIL_TEST_USERS) as the bench
user's, with MAIL_ALLOW_PRIVATE_SERVERS=true (the mail server listens on
the Docker bridge), and set HEARTH_URL, HEARTH_USER and HEARTH_PASS. The mailbox goes in with
POST /api/v1/mail/accounts ({address, username, secret, auth: "password"})
after signing in, or through the web app's Add a mailbox. Then:

    cd web && HEARTH_URL=... HEARTH_USER=... HEARTH_PASS=... BENCH_OUT=../docs/bench/<date>-mail.jsonl \
      npx playwright test -c bench/playwright.config.ts bench/mail.spec.ts
    scripts/bench/mail.sh down           # removes everything

Run heavy steps through /usr/local/bin/loadwait.
