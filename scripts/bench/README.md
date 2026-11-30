# Speed comparisons

Hearth against Nextcloud on the same data, on this server, with throwaway
copies only: nothing here reads or changes a live Nextcloud, mail server
or mailbox. Results and the method of each go in docs/performance.md,
raw numbers in docs/bench/.

## Files, contacts, calendar

    scripts/bench/nextcloud.sh up        # a throwaway Nextcloud 31; prints its URL
    BENCH_NC_APPS="contacts calendar" scripts/bench/nextcloud.sh up   # with those apps
    scripts/bench/nextcloud.sh down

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

Tidings in Nextcloud, Nextcloud Mail and Hearth's mail on one mailbox.

    scripts/bench/mail.sh up             # mail server, 302 messages, Nextcloud with Tidings and Mail
    . /srv/hearth-bench/mail/env
    cd web && NC_PASS=$(cat $NC_PASS_FILE) BENCH_OUT=../docs/bench/<date>-mail.jsonl \
      npx playwright test -c bench/playwright.config.ts bench/mail.spec.ts
    scripts/bench/mail.sh down           # removes everything, the mail server too

mail.sh prints how long Nextcloud Mail's first sync took. For Hearth, start
it behind Caddy as for the other comparisons, add test1's mailbox
($MAIL_TEST_JMAP_URL with its password from $MAIL_TEST_USERS) as the bench
user's, with MAIL_ALLOW_PRIVATE_SERVERS=true (the mail server listens on
the Docker bridge), and set HEARTH_URL, HEARTH_USER and HEARTH_PASS. The mailbox goes in with
POST /api/v1/mail/accounts ({address, username, secret, auth: "password"})
after signing in, or through the web app's Add a mailbox. Hearth alone:

    cd web && HEARTH_URL=... HEARTH_USER=... HEARTH_PASS=... BENCH_OUT=... \
      npx playwright test -c bench/playwright.config.ts bench/mail.spec.ts -g "Hearth Mail"

Run heavy steps through /usr/local/bin/loadwait.
