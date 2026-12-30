# Monitoring

Hearth gives you several ways to watch it:

- a page of the server's state in Administration;
- health checks for your orchestrator or load balancer;
- Prometheus metrics;
- JSON logs without personal content;
- all of this, with timelines of requests, to any OpenTelemetry receiver;
- optional error reports;
- a list of background jobs in Administration;
- a weekly summary by mail.

## Viewing the system state

Administration > System shows how the server and Hearth are doing now,
with small lines for the last hour. The page reads its figures again
every 10 seconds while it is open, and not at all once you leave it or
switch to another tab.

- Server: the load over 1, 5 and 15 minutes, the processors in use,
  memory and swap, and the disk that holds the files (local storage
  only).
- One card per Hearth process (web and jobs when you run them apart):
  how long it has been up, its build, its processors and memory against
  its container's limits, the Go runtime's memory and goroutines, its
  network traffic, and, for the process that answers people, the
  requests and server errors in the last hour.
- Database: its size, connections against `max_connections`, the
  statements that take over 250 ms on average (needs
  `pg_stat_statements`, which the repository's Postgres settings load),
  the search index's tables, and Valkey's memory.
- Background work: the lanes with work waiting or running. A lane marked
  Paused, such as "Paused: memory 82 %", is holding its backlog while the
  server is busy (JOBS_PAUSE_MEMORY_PERCENT and JOBS_PAUSE_CPU_PERCENT);
  what people have just saved still runs. Jobs opens Administration >
  Jobs.
- Services: each service Hearth uses and you have set up (Office, the
  virus scanner, LiteLLM, Qdrant, Vaultwarden, LanguageTool, LiveKit and
  the mail server), Answering or Not answering with the reason. Each is
  asked at most every 30 seconds.
- People: accounts active in the last 5 minutes, 24 hours and 7 days,
  and the accounts, files, storage, shares and links.

Each process samples itself every 10 seconds into Valkey and keeps one
point a minute for the last hour, so the page shows the jobs container
too. For anything older, set
[`GRAFANA_DASHBOARD_URL`](configuration.md#grafana_dashboard_url) and the
page links to your dashboard.

## Using the health checks

| Address | Answers 200 when |
| --- | --- |
| `/healthz` | the process runs |
| `/readyz` | Postgres, Valkey, the file store and the event stream all answer |

Use `/readyz` for load balancers and after a deploy, and `/healthz` for
"restart if dead" checks. The image's own check is `hearth healthcheck`,
which exits 0 when `/healthz` answers:

```yaml
    healthcheck:
      test: ["CMD", "/hearth", "healthcheck"]
```

While Hearth shuts down, `/readyz` answers 503 so the load balancer stops
sending new requests. A jobs container (`HEARTH_ROLE=jobs`) serves only
these two addresses.

## Collecting metrics

Set `METRICS_LISTEN` to serve Prometheus metrics at `/metrics` on a
separate address, for example `:9090`. Scrape both the web and the jobs
containers.

> Warning: Never expose the metrics address publicly. Put it on a
> network only Prometheus reaches.

The main metrics:

- `hearth_http_requests_total` and `hearth_http_request_seconds`, by
  route, method and status;
- `hearth_jobs_total` and `hearth_job_seconds` by job kind and result,
  and `hearth_job_lateness_seconds`;
- the job lanes, from the jobs process: `hearth_job_lane_jobs` by state,
  `hearth_job_lane_due`, `hearth_job_lane_oldest_due_seconds`,
  `hearth_job_lane_held`;
- the Copilot: `hearth_copilot_runs_total`,
  `hearth_copilot_first_word_seconds`, `hearth_copilot_run_seconds`;
- the database pool: `hearth_db_pool_connections` by state, with
  acquires, waits and wait time;
- `hearth_virus_scanner_up`, live event streams, sign-ins, and the Go
  runtime.

Labels are always bounded sets (a route template, a kind, a state),
never an id, a path or a person. Use the Postgres and Valkey exporters of
your choice for those services.

### Setting alerts

These are worth an alert:

- `/readyz` failing for more than a minute;
- `hearth_virus_scanner_up` at 0 for more than a few minutes;
- `hearth_job_lane_oldest_due_seconds` growing for an hour (background
  work is falling behind);
- a rising rate of 5xx in `hearth_http_requests_total`.

## Reading the logs

Hearth writes JSON lines to standard output. Collect them with whatever
you use for Docker logs.

- One line per request: method, route template, status, milliseconds,
  bytes, a request id and the account's id. Health checks are left out.
- Every response carries its request id in `X-Request-Id`, and every line
  logged during that request carries it as `rid`. When someone reports
  an error, ask for the time, find the request line, and follow its
  `rid`.
- One line per finished job, with warnings for retries and errors for
  failures.

> Note: Hearth logs a route such as `/p/booking/{token}` in place of
> an actual booking link. [Configure your reverse proxy](install.md#keeping-sign-in-addresses-private)
> separately. In Hearth's structured logs, file and folder names, paths,
> logins, mail addresses, subjects, searches and texts are replaced by a
> pseudonym (`~` and eight hex digits, the same within one process's
> lines, so you can still follow one file through the log). Tokens and
> secrets become `[redacted]`. The Postgres settings in the repository
> log slow statements without their values.

`LOG_LEVEL` sets the level: `debug`, `info` (the default), `warn` or
`error`.

## Sending everything to an OpenTelemetry receiver

Hearth can send its logs, errors, metrics and timelines over OpenTelemetry
(OTLP), the open standard most monitoring tools take. To use another tool
later, change the address.

Give the web and the jobs containers the address of your receiver, such as
the OpenTelemetry Collector or Grafana Alloy:

```yaml
OTEL_EXPORTER_OTLP_ENDPOINT: http://collector:4318
```

Hearth sends over HTTP, usually port 4318. It does not send over gRPC
(port 4317).

| What | Where it goes | What it holds |
| --- | --- | --- |
| Timelines | `/v1/traces` | each request and background job, with its database queries and its calls to Office, LiteLLM, Qdrant, LanguageTool, LibreTranslate, LiveKit, Vaultwarden, the mail server and S3 storage |
| Logs | `/v1/logs` | the lines of the log, with the timeline each belongs to |
| Errors | `/v1/logs` | errors of the server and the web app, as log records with `exception.type`, `exception.message` and `exception.stacktrace` |
| Metrics | `/v1/metrics` | the metrics of `/metrics`, under the same names, once a minute |

- What Hearth sends follows the rules of [the logs](#reading-the-logs).
  A timeline carries the route template, the query's name, the job's
  kind, the service's name, the status and the times. It carries no
  paths, file names, people, searches, statement texts, addresses,
  headers or error texts.
- Hearth sends in batches in the background. When the receiver is slow or
  away, Hearth drops what it cannot hold and writes a warning at most
  every five minutes. Requests do not wait.
- Health checks have no timeline. An open event stream has one for its
  opening only.
- The log on standard output, `/metrics` and the error reports below work
  as before beside it.

The web container appears as `hearth` and the jobs container as
`hearth-jobs`. `OTEL_SERVICE_NAME` changes the name.

To send timelines only, for example straight to Grafana Tempo or Jaeger,
turn the other two off:

```yaml
OTEL_EXPORTER_OTLP_ENDPOINT: http://tempo:4318
OTEL_LOGS_EXPORTER: none
OTEL_METRICS_EXPORTER: none
```

On a busy server, keep a share of the timelines, here one in ten:

```yaml
OTEL_TRACES_SAMPLER: traceidratio
OTEL_TRACES_SAMPLER_ARG: "0.1"
```

> Note: Hearth starts its own timeline for every request and ignores a
> `traceparent` header sent by a browser or a proxy.

## Sending error reports

Hearth can send errors to a Sentry-compatible service such as GlitchTip.
To turn it on, set:

```yaml
ERROR_REPORTS_SERVER_DSN: https://key@errors.example.org/1
ERROR_REPORTS_WEB_DSN: https://key@errors.example.org/2
ERROR_REPORTS_ENVIRONMENT: production
```

The server and web app use separate projects. The web app reports the
screen name, such as `/meet`, without the invitation. Hearth also
filters private links from error messages and stack traces. Limit
access to these reports and review how long your tracker keeps them.

## Viewing background jobs

Background work (indexing, previews made ahead, text recognition,
imports, backups, timed jobs) runs as jobs. Administration > Jobs lists
them, filtered by All, Waiting, Running, Failed and Done, with a count on
each.

- Each job shows its kind, when it is due or finished, the attempt
  number, and the last error.
- Retry runs a failed job again.
- The bin removes a job that is not running.
- The lanes at the top show how much work is waiting in each lane and
  whether a lane is held back because the server is busy.

Background lanes wait while the server's memory or processors are busy
(`JOBS_PAUSE_MEMORY_PERCENT`, 80 by default, and
`JOBS_PAUSE_CPU_PERCENT`, 90). Heavy work runs faster in the night
window, `JOBS_NIGHT_HOURS` (01:00-07:00 by default) in `JOBS_TIME_ZONE`.

## Receiving the weekly summary

Once a week Hearth mails its administrators a short summary.

> Note: The weekly summary needs outgoing mail (`MAIL_*`, see [the
> configuration reference](configuration.md#mail_smtp_host)).

At the top, "Needs your attention" lists real problems only; a quiet
week says "Nothing needs your attention." It lists:

- a certificate for Hearth's or the Office engine's address that is not
  valid or has less than a quarter of its lifetime left;
- jobs that failed for good, recurring jobs whose latest run failed, and
  jobs waiting after three or more failed attempts;
- uploads the virus scan refused;
- personal storage or a library at 90% of its quota or more, and the
  file store's disk with less than 10% free (local storage only);
- engines that do not answer (Office, the virus scanner, LiteLLM, Qdrant,
  Vaultwarden, LanguageTool, LiveKit), asked twice 15 seconds apart;
- 25 or more errors logged in the week, with the most frequent.

Then a few figures per area: people and sign-ins, storage and links,
sharing and spaces, calendar and notes, Copilot use (counts only, never
what was asked), and the system (versions running, uptime, database size,
slowest routes).

### Configuring the weekly summary

In Administration > Weekly summary you choose whether it is sent, the day
and hour (Monday 08:00 by default), the time zone, and who gets it: all
administrators with an email address, or a list of addresses. Send a
preview now mails the last seven days to your own address at once.

To send a preview from the command line, run:

```sh
docker compose exec -T hearth /hearth digest preview --to admin@example.org
```

To show the summary's settings, recipients and next time, run:

```sh
docker compose exec -T hearth /hearth digest show
```
