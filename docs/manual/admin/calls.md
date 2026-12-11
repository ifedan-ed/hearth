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
- checking that calls work.

> Warning: Talk's encryption has not been reviewed by an outside party
> yet.

## Turning Talk on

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

LiveKit handles media directly over UDP, so run it on the host's network:

```yaml
  hearth-livekit:
    image: livekit/livekit-server:v1.13.7
    restart: unless-stopped
    network_mode: host
    command: ["--config", "/etc/livekit.yaml"]
    environment:
      LIVEKIT_KEYS: "hearth-calls: ${CALLS_LIVEKIT_SECRET}"
    volumes:
      - ./livekit/livekit.yaml:/etc/livekit.yaml:ro
      - ./data/livekit-turn:/etc/livekit-turn:ro
    mem_limit: 8g
    cpus: 4
```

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
```

- `port` is signalling, on 127.0.0.1 behind your proxy.
- `node_ip` is the server's public address.
- `udp_port` carries the media of every call on one UDP port.
- `ips.includes` lists the server's public addresses; without it LiveKit
  also offers each of the host's other addresses.
- A meeting of 50 cameras takes about 1.2 GB and 2.3 cores.
- The webhook goes to Hearth's own port on the host. Hearth checks each
  webhook's signature with the secret.

### Configuring Hearth for calls

On the Hearth containers, set all four of these, or none:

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
with WebSockets passed through. With Caddy:

```
calls.example.org {
	reverse_proxy 127.0.0.1:7895
}
```

### Configuring TURN for strict networks

Some office and hotel networks allow nothing but HTTPS on port 443.
LiveKit's TURN server can carry the media over TLS on 443 for them.

1. Give TURN its own name, such as `calls-turn.example.org`.
2. Put a certificate for it in `data/livekit-turn` (`crt.pem` and
   `key.pem`).
3. Either give LiveKit port 443 on a second address, or let your proxy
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
