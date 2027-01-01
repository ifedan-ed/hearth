# Talk and calls

Talk is Hearth's chat. Messages are encrypted on people's devices, and
the server stores only sealed bytes. Voice and video calls in Talk run
through a LiveKit server of your own, with media encrypted under a key
kept in the chat: end to end in an Encrypted chat, while the server can
read a Standard chat's key.

This page covers:

- turning Talk on;
- GIFs and stickers;
- sticker packs from Telegram;
- bots and webhooks;
- installing LiveKit for calls, with TURN and the firewall;
- checking that calls work;
- calls with people on other servers;
- phone dial-in to meetings;
- recording calls.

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
The example compose file in the Hearth repository
(`deploy/compose/docker-compose.yml`) has these services in the compose
profile `calls`, with a `livekit.yaml` beside it. They start only when
the profile is named: `COMPOSE_PROFILES=calls` in `.env`, or
`docker compose --profile calls up -d`.

Before the first start, set `CALLS_LIVEKIT_SECRET` and
`CALLS_REDIS_PASSWORD` in `.env`, and put the server's public address in
place of `203.0.113.10` in `livekit.yaml` (twice). Copy the
`enabled_codecs` list from the example below into its `room` part:
without it a browser in a call with the Hearth apps hears nothing from
them.

The downloaded file leaves TURN off. The example below includes
the certificate mount for [TURN](#configuring-turn-for-strict-networks).
Leave out that mount if you keep TURN off.

```yaml
  hearth-livekit:
    image: livekit/livekit-server:v1.14.1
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
  are encrypted in the browser, and LiveKit cannot strip redundant audio from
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

## Calls with people on other servers

People can call those on other Hearth servers whom they
[chat with](../user/talk.md#chatting-with-someone-on-another-server). There
is nothing to turn on, but both servers need calls set up and version 1.2.0
or newer.

The server where the chat was started carries the call. Its
`CALLS_LIVEKIT_URL` must be `wss://` and a name, with a port if needed and
no path, and the people of the other server must reach it and its
[ports](#opening-the-firewall). Its LiveKit sees the network addresses of
those in the call.

Hearth adds the other server's calls address to the page's security policy,
only for the people who have a chat there. If your proxy sets a
`Content-Security-Policy` of its own, that address must be allowed in it.

## Recording calls

Hosts can record Talk meetings and calls in Standard chats once LiveKit's
recorder runs beside LiveKit. Calls in Encrypted chats are encrypted end
to end and cannot be recorded. Without the recorder nobody sees Record.
What people see is in [Recording a call](../user/talk.md#recording-a-call).

The recorder opens the call in a browser of its own, shown as Hearth's
speaker view, and writes an MP4 video of it at 1280 by 720. Hearth
takes the finished video from the folder they share, saves it in Files
and deletes the recorder's copy.

One recording takes about one processor core and 0.7 GB of memory
(measured with four people in the call), and between 0.5 and 1.4 GB of
storage an hour. Waiting, the recorder uses about 30 MB of memory. Its
image takes about 4 GB of disk. The server needs at least 4 processor
cores.

1. On the server, make the shared folder. Hearth's user (65532) owns it
   and the recorder's group (0) can write in it:

   ```sh
   sudo install -d -o 65532 -g 0 -m 2770 data/recordings
   ```

2. Give Hearth the folder. In the
   [quick start](quick-start.md#writing-the-compose-file), remove the
   comment marks from `CALLS_RECORDINGS_DIR` and from the
   `./data/recordings` line under `volumes`. In your own compose file add:

   ```yaml
   services:
     hearth:
       environment:
         CALLS_RECORDINGS_DIR: /data/recordings
       volumes:
         - ./data/recordings:/data/recordings
   ```

   If you run background work apart, do the same for that container.

3. Add the recorder. The example compose file has it in the compose
   profile `recorder`:

   ```yaml
     hearth-recorder:
       image: livekit/egress:v1.16.0
       restart: unless-stopped
       network_mode: host
       profiles: [recorder]
       environment:
         EGRESS_CONFIG_BODY: |
           api_key: hearth-calls
           api_secret: ${CALLS_LIVEKIT_SECRET}
           ws_url: ws://127.0.0.1:7895
           redis:
             address: 127.0.0.1:7899
             password: ${CALLS_REDIS_PASSWORD}
           cpu_cost:
             room_composite_cpu_cost: 2
       volumes:
         - ./data/recordings:/data/recordings
       depends_on:
         hearth-livekit-valkey: { condition: service_healthy }
       mem_limit: 4g
       cpus: 4
   ```

4. Set `COMPOSE_PROFILES=calls,recorder` in `.env` (with `dialin` too if
   you use it) and run `docker compose up -d`.

- The recorder must reach Hearth at its public address and LiveKit at
  `CALLS_LIVEKIT_URL`, as a browser does.
- LiveKit and the recorder find each other through
  `hearth-livekit-valkey`. A LiveKit without the `redis` part in
  `livekit.yaml` cannot record.
- The recorder needs no port opened.
- Use the version the example compose file of your Hearth release has.

### Recording several calls at the same time

One call is recorded at a time. To allow more, set
[`CALLS_RECORDINGS_MAX`](configuration.md#calls_recordings_max), and give
`hearth-recorder` 2 more `cpus` and 1 GB more `mem_limit` for each.

### Checking recording

Start a call in a Standard chat you own, select Record, wait for
Recording at the top, talk, and leave. Within two minutes the video is
in Files under Recordings.

- The recorder is not answering: `hearth-recorder` is not running,
  cannot reach LiveKit's Valkey, or has too few processors. It takes a
  recording only while two of its processor cores are free.
- Recording never shows: the recorder cannot open Hearth's address or
  LiveKit's. `docker compose logs hearth-recorder` says which.
- Could not be saved: the folder is not writable for the recorder or
  Hearth, or the person's storage is full.

## Phone dial-in to meetings

People can join a Talk meeting by phone: they call a number, enter the
meeting's PIN, wait in the lobby as "Phone ···1234" (the last four
digits of their number) until someone lets them in, then talk in the
call. Meetings only; chats' calls are encrypted on each device and a phone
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
      context: https://github.com/ifedan-ed/hearth.git#${HEARTH_TAG}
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

