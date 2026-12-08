# Talk and calls

Talk is Hearth's chat. Messages are encrypted on people's devices, and
the server stores only sealed bytes. Voice and video calls in Talk run
through a LiveKit server of your own, with media encrypted end to end
under a key kept in the chat.

This page covers:

- turning Talk on;
- GIFs and stickers;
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

## Making chats for people and changing owners

Administration > Talk > Chats lists group chats with their owner, the
number of members and their kind. Type in Find chats to find one by
name.

To make a group chat that someone else owns (for example a chat that a
service posts its alerts into):

1. Select New chat.
2. Enter the chat's Name.
3. Find and choose its Owner, then its Members.
4. Choose the Kind: Standard (the default; bots can post in it) or
   Encrypted.
5. Select Make.

The chat is in the owner's and the members' lists at once, as if the
owner had made it. You are not a member, and you cannot read it.

To give a chat to another of its members, select Change owner on the
chat, choose the member and select Save. The old owner stays in the
chat as a member. This also gives an owner to a chat whose owner left
(No owner in the list). Guests cannot own a chat, and direct chats have
no owner to change.

From the command line:

```sh
docker compose exec hearth /hearth talk rooms --name alerts
docker compose exec hearth /hearth talk room create --owner alex --name "Server alerts" --member sam --member priya
docker compose exec hearth /hearth talk room owner --room 42 --to sam
```

`hearth talk rooms` prints each chat's id, kind, members, owner and
name. `room create` makes a Standard chat unless `--encrypted` is
given. Both changes, from Administration or the command line, are
written to the audit log (`talk.room_made_for` and
`talk.owner_changed`).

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
    mem_limit: 1g
```

Use the version `deploy/livekit/Dockerfile` names for your Hearth
version. A `livekit.yaml` to start from:

```yaml
port: 7895
bind_addresses:
  - 127.0.0.1
rtc:
  tcp_port: 7896
  port_range_start: 50700
  port_range_end: 50800
  use_external_ip: false
  node_ip: 203.0.113.10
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
| 50700-50800 | UDP | media |
| 50801-51000 | UDP | TURN relays |

Use the ranges from your `livekit.yaml` if you changed them.

## Checking calls

Start a call between two accounts on two networks, for example a computer
on your office network and a phone on mobile data.

- If the call connects on the same network but not across networks, the
  UDP ports or `node_ip` are wrong.
- If it fails only on strict networks, TURN is not reachable.

> Note: Restarting LiveKit ends the calls under way. It keeps no state.
