# Talk and calls

Talk is Hearth's chat. Messages are encrypted on people's devices, and
the server stores only sealed bytes. Voice and video calls in Talk run
through a LiveKit server of your own, with media encrypted end to end
under a key kept in the chat.

This page covers:

- turning Talk on;
- GIFs and stickers;
- sticker packs from Telegram;
- bots and webhooks;
- installing LiveKit for calls, with TURN and the firewall;
- checking that calls work;
- [connecting a plugNmeet server](#connecting-a-plugnmeet-server) for scheduled meetings,
- phone dial-in to meetings.

> Warning: Talk's encryption has not been reviewed by an outside party
> yet.

## Turning Talk on

In the [quick start](quick-start.md#writing-the-compose-file), remove
the comment marks from the two Talk settings in `x-hearth-environment`.
In the [longer example](install.md#writing-the-compose-file), add them to
`services.hearth.environment`. On Kubernetes put them in `config`.

For meetings on a separate server you can leave the `calls` profile
off and all four `CALLS_LIVEKIT_*` settings empty. If you already use
LiveKit, keep the existing call settings.

Talk is off until you set:

```yaml
TALK: "true"
TALK_SEALED_COPY_DEFAULT: "true"
```

`TALK_SEALED_COPY_DEFAULT` must be given with `TALK=true`; Hearth does not
start without it. It decides whether new Talk accounts keep Hearth's
sealed copy of their key:

- `true`: any sign-in opens a person's earlier messages, on any new
  device and after an administrator resets their password, with no
  recovery phrase. Each use of the copy is recorded in the audit log.
- `false`: messages can be opened only on devices that already hold the
  key or get it from another of the person's devices.

`true` suits most organisations: people never lose their messages.

> Warning: With `false`, the server can never open anyone's messages,
> and people who lose all their devices lose their history.

## Enabling GIFs and stickers

In Administration > Talk you can turn on GIFs and stickers from GIPHY and
upload sticker packs (Sticker packs, New pack, Add).

The GIPHY switch stays off until `GIPHY_API_KEY` is set to a key from
GIPHY's developer site.

> Note: The browser searches GIPHY directly, as GIPHY requires, so the
> key is given to signed-in browsers and the page allows GIPHY's
> addresses.

## Sticker packs from Telegram

People can add sticker packs from Telegram to Talk once you give Hearth
a Telegram bot's token. The bot needs no rights and joins no chat: its
token only lets the server read public sticker packs.

1. In Telegram, open a chat with @BotFather and send `/newbot`. Give the
   bot any name.
2. Put the token BotFather answers with in the deployment's `.env`:

```sh
TELEGRAM_BOT_TOKEN=<token>
```

3. Deploy the settings.

A person then adds a pack in a chat: GIFs and stickers > Stickers >
Packs, and pastes the pack's link (`t.me/addstickers/<name>`) or its
name. The server fetches the pack from Telegram once, converts every
sticker to a WebP picture (animated ones to animated WebP) and keeps
only that. A pack is kept once for the whole server; each person adds it
to their own picker, and the next person who adds it has it at once.

Sticker packs belong to their artists; Hearth ships none, and which
packs your server brings in is your choice as its administrator.

Administration > Talk > Packs from Telegram lists every pack on the
server with its number of stickers, its size and how many people have
it. Remove takes a pack off the server and out of everyone's picker. A
sticker from it that someone has not loaded yet then shows as Sticker
not available.

To give everyone a pack, paste its link or name into Pack link there and
select Add for everyone. Once it is brought in it is in every person's
picker, including people added later; each person can hide it from
their own. The pack's switch turns this off again: the pack then stays
only with the people who added it themselves.

> Note: Video stickers are converted by ffmpeg (`FFMPEG_PATH`, set in
> the image). It runs confined to one folder, which only a statically
> linked ffmpeg can do. Without one, a pack's video stickers are left
> out and the rest is added.

Limits, per sticker: 256 pixels (320 for a still one), 6 seconds,
512 KB once converted. A sticker over a limit is left out of its pack.

## A chat that a service posts into

To have a service (a monitor, a build server) post its alerts into a
chat that the right people read, use an ordinary chat and a webhook:

1. The person who should own the chat makes it: in Talk, New > New
   chat, with the members added, a Group name (for example Server
   alerts) and the Kind Standard, then Start.
2. In the chat, open Chat details > Bots, enter the webhook's name and
   select Make. As an administrator you can instead select New bot in
   Administration > Talk > Bots, choose Webhook and choose the chat.
3. Copy the address shown. It is shown only this once.
4. Give the address to the service. It posts with a POST request:

```sh
curl -X POST -H 'Content-Type: application/json' \
  -d '{"text": "Disk on db1 at 91%"}' \
  https://hearth.example.com/api/v1/talk/hooks/<token>
```

Encrypted chats refuse bots, so the chat must be Standard.

## Managing bots

Bots post into Standard group chats only; Encrypted chats refuse them.
Administration > Talk > Bots lists every bot. Select New bot and choose
its kind:

- Webhook: another service posts into one chat through a secret
  address. Choose the chat. The address is shown once when the webhook
  is made; it works until the webhook is turned off, deleted or given a
  new address.
- Outgoing bot: Hearth sends each member's message in the bot's chats
  to its address, signed with the bot's secret, and posts the bot's
  answer back. Choose its chats, or turn on Owners may add it to any
  chat so that group owners add it themselves from Chat details > Bots.
  The signing secret is shown once.

Owners of a group can also make webhooks for their own chat in Chat
details > Bots.

For each bot you can:

- turn it off (its webhook address then answers as if it did not
  exist, and an outgoing bot is sent nothing);
- change its name, chats, address and limit (pencil);
- make a new address or secret (key); the old one stops working at once;
- delete it.

Messages a minute limits how many messages a bot posts (default 20).
Requests over the limit are refused, and the first refusal each minute
is written to the audit log.

An outgoing bot's address must be on the internet: Hearth refuses
private and local addresses unless Private network is on for that bot.
Requests time out after 10 seconds and are tried three times at most;
an answer of 4xx or a redirect is not tried again. Failed deliveries
are written to the audit log with their reason, never with the
address, the secret or the message.

Every change to a bot, and each bot added to or removed from a chat,
is written to the audit log. Users' side, including how a bot checks
the signature, is in [Talk](../user/talk.md#bots-that-answer).

## Setting up calls

Calls need a LiveKit server.

> Note: Without the four `CALLS_LIVEKIT_*` settings Talk works, but has
> no call button.

### Installing the LiveKit container

LiveKit handles media directly over UDP, so run it on the host's network.
The example compose file in the hearth-server repository
(`deploy/compose/docker-compose.yml`) has these services in the compose
profile `calls`, with a `livekit.yaml` beside it. They start only when
the profile is named: `COMPOSE_PROFILES=calls` in `.env`, or
`docker compose --profile calls up -d`.

The downloaded file leaves TURN off. The example below includes
the certificate mount for [TURN](#configuring-turn-for-strict-networks).
Leave out that mount if you keep TURN off.

```yaml
  hearth-livekit:
    image: livekit/livekit-server:v1.13.7
    restart: unless-stopped
    network_mode: host
    profiles: [calls]
    command: ["--config", "/etc/livekit.yaml"]
    environment:
      LIVEKIT_KEYS: "hearth-calls: ${CALLS_LIVEKIT_SECRET}"
      REDIS_PASSWORD: ${CALLS_REDIS_PASSWORD}
    volumes:
      - ./livekit.yaml:/etc/livekit.yaml:ro
      - ./data/livekit-turn:/etc/livekit-turn:ro
    depends_on:
      hearth-livekit-valkey:
        condition: service_healthy
    mem_limit: 8g
    cpus: 4

  hearth-livekit-valkey:
    image: valkey/valkey:9-alpine
    restart: unless-stopped
    network_mode: host
    profiles: [calls]
    command: ["sh", "-c", "exec docker-entrypoint.sh valkey-server --bind 127.0.0.1 --port 7899 --requirepass \"$$CALLS_REDIS_PASSWORD\" --appendonly no --save '' --maxmemory 64mb --maxmemory-policy noeviction"]
    environment:
      CALLS_REDIS_PASSWORD: ${CALLS_REDIS_PASSWORD}
    healthcheck:
      test: ["CMD-SHELL", "REDISCLI_AUTH=\"$$CALLS_REDIS_PASSWORD\" valkey-cli -p 7899 ping | grep -qx PONG"]
      interval: 10s
      retries: 10
    mem_limit: 128m
```

LiveKit keeps its rooms in a Redis of its own, `hearth-livekit-valkey`,
a Valkey on 127.0.0.1:7899, apart from Hearth's Valkey. LiveKit's SIP
service for phone dial-in reaches LiveKit through it. Set
`CALLS_REDIS_PASSWORD` in `.env` (`openssl rand -hex 24`). It keeps
nothing on disk and needs no backup: after a restart, Hearth writes its
dial-in settings into LiveKit again within a minute.

Use the version `deploy/livekit/Dockerfile` names for your Hearth
version. A `livekit.yaml` to start from:

```yaml
port: 7895
bind_addresses:
  - 127.0.0.1
rtc:
  tcp_port: 7896
  udp_port: 7897
  use_external_ip: false
  node_ip: 203.0.113.10
  ips:
    includes:
      - 203.0.113.10/32
turn:
  enabled: true
  domain: calls-turn.example.org
  tls_port: 5360
  cert_file: /etc/livekit-turn/crt.pem
  key_file: /etc/livekit-turn/key.pem
  relay_range_start: 50801
  relay_range_end: 51000
webhook:
  api_key: hearth-calls
  urls:
    - http://127.0.0.1:8080/api/v1/talk/calls/hook
room:
  empty_timeout: 30
  departure_timeout: 20
  enabled_codecs:
    - mime: audio/opus
    - mime: audio/PCMU
    - mime: audio/PCMA
    - mime: video/VP8
    - mime: video/H264
    - mime: video/VP9
    - mime: video/AV1
    - mime: video/H265
    - mime: video/rtx
redis:
  address: 127.0.0.1:7899
```

- `port` is signalling, on 127.0.0.1 behind your proxy.
- `node_ip` is the server's public address.
- `udp_port` carries the media of every call on one UDP port.
- `ips.includes` lists the server's public addresses; without it LiveKit
  also offers each of the host's other addresses.
- `enabled_codecs` is LiveKit's list without `audio/red`. Calls in chats
  are encrypted end to end, and LiveKit cannot strip redundant audio from
  encrypted audio: with it on, a browser in a call with the Hearth
  apps heard nothing from them.
- A meeting of 50 cameras takes about 1.2 GB and 2.3 cores.
- The webhook goes to Hearth's own port on the host. Hearth checks each
  webhook's signature with the secret.

### Configuring Hearth for calls

On the Hearth containers, set all four of these, or none.
In the [quick start](quick-start.md#writing-the-compose-file), set
`CALLS_LIVEKIT_SECRET` in `.env`. Uncomment the other three entries
in `x-hearth-environment` and replace `calls.example.org` in both URLs.

```yaml
CALLS_LIVEKIT_URL: wss://calls.example.org
CALLS_LIVEKIT_API_URL: https://calls.example.org
CALLS_LIVEKIT_KEY: hearth-calls
CALLS_LIVEKIT_SECRET: ${CALLS_LIVEKIT_SECRET}
```

| Setting | Meaning |
| --- | --- |
| `CALLS_LIVEKIT_URL` | where browsers reach LiveKit, a `wss://` address |
| `CALLS_LIVEKIT_API_URL` | where Hearth reaches LiveKit's API, to take someone out of a call |
| `CALLS_LIVEKIT_KEY` | the name of the API key LiveKit runs with (the name in `LIVEKIT_KEYS`) |
| `CALLS_LIVEKIT_SECRET` | that key's secret, at least 32 characters (`openssl rand -hex 32`) |

Hearth adds the LiveKit address to the page's allowed connections and
allows the camera, microphone and screen sharing on its pages only when
calls are set up.

### Configuring the proxy

Give LiveKit its signalling address through the same proxy as Hearth,
with WebSockets passed through. Add these sites to the
[Hearth Caddyfile](install.md#configuring-caddy), keeping its global log
filter. Call addresses can also contain a temporary token.

```
http://calls.example.org {
	redir https://calls.example.org/ 303
}

calls.example.org {
	reverse_proxy 127.0.0.1:7895
}
```

### Configuring TURN for strict networks

Some office and hotel networks allow nothing but HTTPS on port 443.
LiveKit's TURN server can carry the media over TLS on 443 for them.

1. Give TURN its own name, such as `calls-turn.example.org`.
2. Put a certificate for it in `data/livekit-turn` (`crt.pem` and
   `key.pem`). Add the `/etc/livekit-turn` mount shown
   [above](#installing-the-livekit-container) to `hearth-livekit`.
3. Replace the `turn` section in `livekit.yaml` with the example
   above, using your TURN domain.
4. Either give LiveKit port 443 on a second address, or let your proxy
   pass TLS for that name through untouched to LiveKit's `tls_port`.
   With Caddy this needs the layer 4 module; with nginx, the `stream`
   module with `ssl_preread`.

> Note: If the proxy sends the PROXY protocol header to LiveKit, add
> `proxy_protocol: true` under `turn`, so LiveKit sees the real client
> addresses.

### Opening the firewall

Open these to the internet:

| Port | Protocol | For |
| --- | --- | --- |
| 443 | TCP | Hearth, signalling, and TURN over TLS |
| 7896 | TCP | media over TCP when UDP is blocked |
| 7897 | UDP | media |
| 50801-51000 | UDP | TURN relays |

Use the ports from your `livekit.yaml` if you changed them.

## Checking calls

Start a call between two accounts on two networks, for example a computer
on your office network and a phone on mobile data.

- If the call connects on the same network but not across networks, the
  UDP ports or `node_ip` are wrong.
- If it fails only on strict networks, TURN is not reachable.

> Note: Restarting LiveKit ends the calls under way. It keeps no state.

## Connecting a plugNmeet server

You can offer plugNmeet for individual calendar events and bookings.
Check that your installed release includes the plugNmeet connection.
[Turn on Talk](#turning-talk-on) first. Talk calls and meetings keep
their own media service. People joining a plugNmeet room use the
meeting server's web client. They share their display names and media
with that server.

### Preparing the meeting server

1. Install the [plugNmeet server and web client](https://www.plugnmeet.org/docs/installation)
   or use an existing installation. Give the web client and its API a
   dedicated HTTPS origin, such as `https://meet.example.org`. Use a
   different hostname from Hearth.
2. Check the [media and TURN ports](https://www.plugnmeet.org/docs/firewall)
   from outside your network. Both IPv4 and IPv6 records, if present,
   must point at a working listener. The meeting browser needs secure
   connections to the media and messaging services too.
3. Read the API key and secret from the meeting server's client settings.
   Use the plugNmeet values. The LiveKit key and secret belong to the
   media server only. Keep the two plugNmeet values in separate files
   on the Hearth server.
4. Under `client.webhook_conf` on the meeting server, turn on signed
   notifications and set the URL for your Hearth installation. Keep
   per-meeting callbacks off. Restart the provider after changing its
   configuration.

For a Hearth server at `https://hearth.example.org`, the provider's
settings include the following entries.

```yaml
client:
  webhook_conf:
    enable: true
    url: https://hearth.example.org/api/v1/meetings/plugnmeet/hook
    enable_for_per_meeting: false
analytics_settings:
  enabled: false
```

Check that the sender verifies the destination's certificate and
hostname. If it does not, send notifications through a local proxy
that verifies both and forwards only the
[signed callback](api.md#plugnmeet-notifications) to Hearth. Keep
tokens, meeting links and request bodies out of access and error logs
on both servers. Follow the [proxy examples](install.md#keeping-sign-in-addresses-private)
for your installation.

### Connecting with Docker Compose

In your Compose folder, put the key in `secrets/plugnmeet-api-key`
and the secret in `secrets/plugnmeet-api-secret`. The secret must be
at least 32 bytes. Each file contains just its value. Make them
readable only by the container user.

```sh
sudo chown 65532:65532 secrets/plugnmeet-api-key secrets/plugnmeet-api-secret
sudo chmod 400 secrets/plugnmeet-api-key secrets/plugnmeet-api-secret
```

Add the three settings below to `x-hearth-environment` in the
[quick start](quick-start.md#writing-the-compose-file) or to
`services.hearth.environment` in the
[longer example](install.md#writing-the-compose-file). Keep the
other settings, including the two [Talk settings](#turning-talk-on).

```yaml
PLUGNMEET_URL: https://meet.example.org
PLUGNMEET_API_KEY_FILE: /run/hearth/plugnmeet-api-key
PLUGNMEET_API_SECRET_FILE: /run/hearth/plugnmeet-api-secret
```

Append these two mounts to `services.hearth.volumes`. If you run
background jobs separately, give the jobs container the same settings
and mounts.

```yaml
- type: bind
  source: ./secrets/plugnmeet-api-key
  target: /run/hearth/plugnmeet-api-key
  read_only: true
  bind:
    create_host_path: false
- type: bind
  source: ./secrets/plugnmeet-api-secret
  target: /run/hearth/plugnmeet-api-secret
  read_only: true
  bind:
    create_host_path: false
```

For a private certificate authority, add another read-only mount for
the PEM bundle. Set [PLUGNMEET_CA_FILE](configuration.md#plugnmeet_ca_file)
to the mounted path inside the container.

Check the configuration without printing the values and apply it.

```sh
docker compose config --quiet
docker compose up -d
```

If you replace a file on a running installation without changing
the Compose settings, run
`docker compose up -d --no-deps --force-recreate hearth`.
Include `hearth-jobs` in that command if it runs separately.

### Connecting on Kubernetes

Create a Secret called `hearth-meetings` in the Hearth namespace
with the two keys shown below. Add these entries to your existing
[chart values](install.md#installing-on-kubernetes) for all roles.
Leave off `roles` so web, jobs and the migration Job see the files.
Apply the updated values and wait for the web and jobs pods to be ready.

```yaml
config:
  PLUGNMEET_URL: https://meet.example.org
secrets:
  files:
    PLUGNMEET_API_KEY_FILE: {secret: hearth-meetings, key: plugnmeet-api-key}
    PLUGNMEET_API_SECRET_FILE: {secret: hearth-meetings, key: plugnmeet-api-secret}
```

With a private certificate authority, also mount the CA certificates
and set [PLUGNMEET_CA_FILE](configuration.md#plugnmeet_ca_file).
Browsers need to trust the meeting server too.
After replacing the contents of a Secret, restart both Deployments.

### Checking a meeting

1. In Calendar, create an event that does not repeat. Choose
   plugNmeet under Video meeting or turn on Add plugNmeet meeting
   and save.
2. Open the saved event and select Join. Keep the Hearth page open.
   The meeting opens in a new tab after you select Join there.
3. Open the Hearth invitation in a private browser window. Enter a
   name and join. With the lobby on, select Let in on the organiser's
   Hearth page.
4. Check sound and video both ways. Test once from another network.
5. On the Hearth page, select End meeting and confirm. Check that the
   invitation no longer admits anyone.
6. In Appointments, create a booking page and select plugNmeet under
   How to meet. Make a test booking, change its time, then cancel
   it. Check the event and the invitation after each change.

Share the Hearth invitation. A private address in the meeting tab
expires and can give another person your place in the meeting.
If the new tab is blocked, allow pop-ups for Hearth and select Join
again. If the meeting service is unavailable, check the URL, certificate,
credentials and both services' logs before retrying.

### Recording plugNmeet meetings

Recording is off unless you turn it on. It needs plugNmeet's recorder
beside the meeting server, which joins a room as a hidden browser and
writes an MP4 there:

1. Install [plugnmeet-recorder](https://www.plugnmeet.org/docs/installation/recorder)
   with the same API key, secret and NATS settings as the server, and
   the server's `recording_files` folder as its storage. Give it its own
   shared memory (about 1 GB). Each recording running uses 1 to 2 CPU
   cores while it records and converts; set its `max_limit` to what the
   host can spare (one on a 4-core host).
2. Send the server's webhook to Hearth (above). Hearth reads
   `recording_proceeded` to learn a recording is ready, and also asks
   the server every minute for recordings it may have missed.
3. Set [PLUGNMEET_RECORDING](configuration.md#plugnmeet_recording) to
   `true` and restart Hearth.

Organisers then see Allow recording on a plugNmeet meeting's page and in
a booking type. Off by default; turning it on moves the meeting to a
new room that allows recording. A moderator starts the recording in
the meeting. Within a few minutes of its end, Hearth's jobs download it
with a short-lived download token, save it to the organiser's Files
under Recordings (it counts against their quota; files over 8 GB are
refused; a full quota is said at the first try), notify them, list it
on the meeting and the event, and delete it on the meeting server. A
download that fails is retried with a growing wait for about half a
day, then the organiser is told and the file is left for the server's
own clean-up. Keep one: for example a `tmpfiles.d` rule that removes
recordings older than seven days. The two servers' clocks may differ by
up to 30 seconds; beyond that Hearth refuses the server's notifications.
Use Valkey 9 or Redis 7.4 or later for the meeting server's cache: with
an older one, polls with a time limit fail.

To check the recorder without people, start a disposable room, have a
headless browser join it as moderator, start and stop a recording, and
confirm the file appears, downloads and deletes through the API.

Finish or cancel outstanding meetings before removing the connection
or changing the API key or host. The server keeps the original
connection with each meeting. Removing the
[connection settings](configuration.md#optional-plugnmeet-connection)
turns off new plugNmeet meetings.

## Phone dial-in to meetings

People can join a Talk meeting by phone: they call a number, enter the
meeting's PIN, wait in the lobby as "Phone ···1234" (the last four
digits of their number) until someone lets them in, then talk in the
call. Meetings only; chats' calls are encrypted end to end and a phone
cannot join them.

You need a SIP trunk from a telephone provider with at least one phone
number, sent to your server.

### Running the dial-in services

Dial-in needs two more containers beside LiveKit and its Valkey:

- `hearth-sip`, LiveKit's SIP service, which takes the calls from the
  provider;
- `hearth-dialin`, Hearth's dial-in agent, which asks callers for the
  meeting's PIN and brings them into the call.

Both run on the host's network. The example compose file has them in
the compose profile `dialin`, so that they start only when named:

```yaml
  hearth-sip:
    image: livekit/sip:v1.27.0
    restart: unless-stopped
    network_mode: host
    profiles: [dialin]
    environment:
      SIP_CONFIG_BODY: |
        api_key: hearth-calls
        api_secret: ${CALLS_LIVEKIT_SECRET}
        ws_url: ws://127.0.0.1:7895
        redis:
          address: 127.0.0.1:7899
          password: ${CALLS_REDIS_PASSWORD}
        sip_port: 5060
        rtp_port: 51001-51200
        use_external_ip: false
        nat_1_to_1_ip: 203.0.113.10
        logging:
          level: info
    depends_on:
      hearth-livekit-valkey:
        condition: service_healthy
    mem_limit: 512m

  hearth-dialin:
    image: hearth-dialin:local
    build:
      context: https://github.com/ifedan-ed/hearth-server.git#main
      dockerfile: deploy/dialin/Dockerfile
    restart: unless-stopped
    network_mode: host
    profiles: [dialin]
    environment:
      DIALIN_LISTEN: 127.0.0.1:7898
      LIVEKIT_URL: ws://127.0.0.1:7895
      LIVEKIT_API_URL: http://127.0.0.1:7895
      LIVEKIT_KEY: hearth-calls
      LIVEKIT_SECRET: ${CALLS_LIVEKIT_SECRET}
      HEARTH_URL: http://127.0.0.1:8080
    mem_limit: 256m
```

- `nat_1_to_1_ip` is the server's public address, the same as LiveKit's
  `node_ip`.
- `rtp_port` is the range for the calls' audio. It must not overlap
  LiveKit's TURN relay range.
- `HEARTH_URL` is Hearth's own port on the host, as in LiveKit's
  webhook. The agent signs its requests with the LiveKit secret.
- The agent is built from the Hearth source (`deploy/dialin/Dockerfile`,
  the `dialin` folder only). When you upgrade Hearth, rebuild it with
  `docker compose build --pull hearth-dialin`.

Start them with LiveKit's profile and theirs: set
`COMPOSE_PROFILES=calls,dialin` in `.env` and run `docker compose up -d`,
or:

```sh
docker compose --profile calls --profile dialin up -d
```

They can run before any number is set: until then LiveKit has no trunk,
so the SIP service turns every call away, and the agent does nothing.
Without the profile they never start, and Talk and calls work as
before.

Idle, `hearth-sip` uses about 20 MB of memory and `hearth-dialin` about
9 MB, with almost no processor time. Each phone caller adds a few percent
of one processor core, mostly for converting the phone's audio to the
call's (an estimate).

### Turning on dial-in

Dial-in stays off, with no PINs or phone numbers shown anywhere, until a
number is entered in Administration > Talk > Phone dial-in. The numbers
and the provider's addresses are set there, not in the environment.
Saved, they work at once, with no restart: Hearth writes a trunk and a
dispatch rule into LiveKit, which accept calls to those numbers from
those addresses only.

These steps use a Twilio number and an Elastic SIP trunk.

1. Buy a number. In the Twilio Console, open Phone Numbers > Buy a
   number, pick a number with Voice, and buy it.
2. Create the trunk. Open Elastic SIP Trunking > Trunks > Create new SIP
   Trunk and name it, for example Hearth. Leave Secure Trunking off:
   the SIP service takes plain SIP on port 5060.
3. Point the trunk at your server. In the trunk's Origination, add an
   Origination URI of `sip:<your server's public IP address>:5060`,
   priority 10, weight 10. The trunk's Termination is for calls out and
   is not used.
4. Put the number on the trunk. In the trunk's Numbers, add the number
   you bought.
5. In Hearth, open Administration > Talk > Phone dial-in:
   - Label and Number: what the number is shown as (for example United
     States) and the number in international form (+15550100000).
     Select Number to add a row for each further number.
   - Provider addresses: Twilio's signalling addresses, one per line.
     Twilio's page "IP addresses for Elastic SIP Trunking" lists them;
     these were current in December 2026:

     ```text
     54.172.60.0/30
     54.244.51.0/30
     54.171.127.192/30
     35.156.191.128/30
     54.65.63.192/30
     54.169.127.128/30
     54.252.254.64/30
     177.71.206.192/30
     ```

   Select Save.
6. If your server has a firewall, open the dial-in ports
   ([Opening the firewall for dial-in](#opening-the-firewall-for-dial-in)).
7. Make a test call. Open a meeting's page: it now shows Join by phone
   with the number and a PIN. Call the number from a phone, enter the
   PIN and #, and let "Phone ···1234" in from the meeting's lobby. Talk
   both ways, then hang up. If something fails, see
   [Checking dial-in](#checking-dial-in).

To turn dial-in off again, remove the numbers and addresses and select
Save: Hearth takes its trunk out of LiveKit and meetings stop showing
PINs. The two containers can keep running; `docker compose stop
hearth-sip hearth-dialin` stops them.

Other providers work the same way: one that sends calls to a SIP
address with IP authentication (Telnyx, for example), the number pointed
at `sip:<your server's public address>:5060`, and the provider's
signalling addresses in Provider addresses. Numbers in some countries,
Nigeria among them, need company documents before calls reach you.

### Opening the firewall for dial-in

If the server has a firewall, open these for dial-in only, beside
LiveKit's ports in [Opening the firewall](#opening-the-firewall):

| Port | Protocol | For |
| --- | --- | --- |
| 5060 | UDP and TCP | the provider's call signalling |
| 51001-51200 | UDP | the calls' audio |

You can limit them to the provider's addresses: port 5060 to its
signalling addresses (the Provider addresses list), and the audio range
to its media addresses. Twilio's media comes from 168.86.128.0/18.
Without a firewall rule, LiveKit still accepts calls only from the
Provider addresses.

### What people see

- Each Talk meeting's page shows Join by phone with the numbers and a
  nine-digit PIN. The event description and booking confirmations
  include the same details.
  Meetings on other services do not use Hearth's dial-in numbers.
- Each phone number has 10 PIN tries an hour. A caller with a withheld
  number counts as one caller.
- The caller's full number is never shown or stored; only its last four
  digits.

### Checking dial-in

Call the number from a phone, enter the PIN of a meeting you have open,
and let yourself in from the meeting's page.

- No answer at all: the provider's address is not in Provider
  addresses, port 5060 is closed, or `hearth-sip` is not running.
- Answered but silent, or the PIN is not heard: the audio ports are
  closed.
- `docker compose logs hearth-dialin` shows each call.

