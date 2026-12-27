// A small stand-in for another server that shares with this one (Open
// Cloud Mesh), on 127.0.0.1: the test server reaches it there
// (FEDERATION_ALLOW_INSECURE in scripts/e2e-server.sh). It speaks the
// protocol's first version, which signs nothing, so an offer in its name
// can be posted by the spec itself. It keeps what is sent to it in got,
// and more answers the paths a spec wants besides; false leaves a request
// without an answer. talkServer is one that signs, as chats need: a
// Hearth with one person, Ana Sousa.
import { createHash, generateKeyPairSync, sign } from 'node:crypto'
import { createServer } from 'node:http'
import type { AddressInfo } from 'node:net'
import { callHost, type Act } from './other-calls'

export async function otherServer(more: Record<string, (body: string, bytes: Buffer) => unknown> = {}, described: (address: string) => object = () => ({})) {
  let address = ''
  const got: { path: string; body: string }[] = []
  const server = createServer((req, res) => {
    const parts: Buffer[] = []
    req.on('data', (b: Buffer) => parts.push(b))
    req.on('end', () => {
      const bytes = Buffer.concat(parts)
      const body = bytes.toString()
      const say = (status: number, v: unknown) => { res.writeHead(status, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(v)) }
      const path = (req.url ?? '').split('?')[0]
      if (path === '/.well-known/ocm') return say(200, { enabled: true, apiVersion: '1.0-proposal1', endPoint: `${address}/ocm`, resourceTypes: [], ...described(address) })
      got.push({ path, body })
      if (more[path]) {
        const answer = more[path](body, bytes)
        if (Buffer.isBuffer(answer)) res.writeHead(200, { 'Content-Type': 'application/octet-stream' }).end(answer)
        else if (typeof answer === 'string') res.writeHead(200, { 'Content-Type': 'text/html' }).end(answer)
        else if (answer !== false) say(200, answer)
      } else say(path === '/ocm/shares' || path === '/ocm/notifications' ? 201 : 404, {})
    })
  })
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok))
  address = `http://127.0.0.1:${(server.address() as AddressInfo).port}`
  return { address, got, closeCalls: () => server.closeAllConnections(), close: () => { server.closeAllConnections(); server.close() } }
}

// hearthTalk is what a Hearth with Talk says of itself.
export const hearthTalk = (protocols: Record<string, string>) => (address: string) => ({ capabilities: ['http-sig', 'notifications', 'protocol-object', 'invites'], inviteAcceptDialog: '/accept',
  jwksUri: `${address}/ocm/jwks`, resourceTypes: [{ name: 'hearth-talk', shareTypes: ['user'], protocols }] })

// signing is a server's key: what its jwks answers, and post, which sends
// Hearth something signed as Open Cloud Mesh says (RFC 9421).
export function signing(hearth: string) {
  const { publicKey, privateKey } = generateKeyPairSync('ed25519')
  const jwks = () => ({ keys: [{ ...publicKey.export({ format: 'jwk' }), alg: 'Ed25519', kid: 'test', use: 'sig' }] })
  const post = async (path: string, data: unknown) => {
    const url = `${hearth}/ocm${path}`
    const body = JSON.stringify(data)
    const digest = `sha-256=:${createHash('sha256').update(body).digest('base64')}:`
    const params = `("@method" "@target-uri" "content-digest" "content-length");created=${Math.floor(Date.now() / 1000)};keyid="test";tag="ocm"`
    const base = `"@method": POST\n"@target-uri": ${url}\n"content-digest": ${digest}\n"content-length": ${Buffer.byteLength(body)}\n"@signature-params": ${params}`
    const res = await fetch(url, { method: 'POST', body, headers: { 'Content-Type': 'application/json', 'Content-Digest': digest,
      'Signature-Input': `ocm=${params}`, Signature: `ocm=:${sign(null, Buffer.from(base), privateKey).toString('base64')}:` } })
    const said = await res.text()
    if (!res.ok) throw new Error(`${path}: ${res.status} ${said}`)
    return said
  }
  return { jwks, post }
}

type FarMessage = { seq: number; num: number; at: string; from: string; kind: number; ref?: number; client: string; payload: string }

// talkServer answers what a chat's servers ask each other (internal/talk
// servers.go). As the chat's own server it keeps messages, each numbered as
// it comes, and stores one sent twice once, and its files, numbered from 1;
// away: it answers nothing.
export async function talkServer(hearth: string) {
  const { jwks, post } = signing(hearth)
  const t = { away: false, messages: [] as FarMessage[], files: [] as Buffer[], room: Math.floor(Math.random() * 1e9) + 1 }
  const wire = (from: string, payload: object): FarMessage => ({ seq: t.messages.length + 1, num: t.messages.length + 1, at: new Date().toISOString(), from, kind: 1,
    client: Buffer.from(createHash('sha256').update(String(Math.random())).digest().subarray(0, 16)).toString('base64'), payload: Buffer.from(JSON.stringify({ v: 1, ...payload })).toString('base64') })
  const calls = callHost()
  const update = (after: number) => ({ server: other.address, room: t.room, after, messages: t.messages.slice(after), ...calls.told() })
  const other = await otherServer({
    '/ocm/jwks': jwks,
    '/ocm/talk/say': (body) => {
      if (t.away) return false
      const { room, from, after, message, call } = JSON.parse(body) as { room: number; from: string; after: number; message?: Omit<FarMessage, 'seq' | 'num' | 'at' | 'from'>; call?: Act }
      if (room !== t.room) return {} // the group's: nothing new
      if (call) return { token: calls.act(from, call), update: update(after) }
      if (!message) return { update: update(after) }
      let m = t.messages.find((x) => x.client === message.client)
      const again = !!m
      if (!m) t.messages.push(m = { ...message, from, seq: t.messages.length + 1, num: t.messages.length + 1, at: new Date().toISOString() })
      return { sent: { seq: m.seq, at: m.at, again }, update: update(after) }
    },
    '/ocm/talk/update': (body) => {
      const { after, messages = [], group } = JSON.parse(body) as { after: number; messages?: FarMessage[]; group?: { rev: number } }
      return { seq: messages.at(-1)?.seq ?? after, rev: group?.rev }
    },
    '/ocm/invite-accepted': (body) => {
      if ((JSON.parse(body) as { token: string }).token !== 'from-ana') return { userID: 'bo', email: 'bo@example.org', name: 'Bo Lindqvist' }
      return { userID: 'ana', email: 'ana@example.org', name: 'Ana Sousa' }
    },
    '/accept': () => '<!doctype html><title>Accept</title><p>Accept',
    '/ocm/talk/attach': (_, bytes) => ({ id: t.files.push(bytes) }),
    '/ocm/talk/file': (body) => t.files[(JSON.parse(body) as { file: number }).file - 1],
  }, hearthTalk({ 'hearth-talk': '/ocm/talk' }))
  const ana = `ana@${other.address}`
  return {
    ...other, ana, state: t, calls,
    // call has Ana call, with the key in the call's notice; told says how
    // the call is now.
    call: async (key: Buffer) => {
      const after = t.messages.length
      t.messages.push({ ...wire(ana, { notice: 'call', key: key.toString('base64') }), kind: 5 })
      calls.act(ana, { do: 'start', seq: after + 1 })
      const u = update(after)
      await post('/talk/update', { ...u, call: { ...u.call, ring: true } })
    },
    told: () => post('/talk/update', update(t.messages.length)),
    // ask has Ana ask somebody here to chat.
    ask: (to: string, name = 'Ana Sousa', from = ana) => post('/shares', { shareWith: `${to}@${hearth}`, name: 'Chat', providerId: String(t.room), owner: from, ownerDisplayName: name,
      sender: from, senderDisplayName: name, shareType: 'user', resourceType: 'hearth-talk', protocol: { name: 'hearth-talk', 'hearth-talk': { account: from } } }),
    // accepted has Ana accept an invitation made here; what it answers.
    accepted: (token: string) => post('/invite-accepted', { recipientProvider: other.address, token, userID: 'ana', email: 'ana@example.org', name: 'Ana Sousa' }),
    // group has Ana add somebody here to a group of her server, with her
    // friend Bo in it.
    group: async (to: string, name: string, description: string) => {
      const room = t.room + 1
      await post('/shares', { shareWith: `${to}@${hearth}`, name, providerId: String(room), owner: ana, ownerDisplayName: 'Ana Sousa',
        sender: ana, senderDisplayName: 'Ana Sousa', shareType: 'user', resourceType: 'hearth-talk', protocol: { name: 'hearth-talk', 'hearth-talk': { account: ana, group: true, rev: 1 } } })
      await post('/talk/update', { server: other.address, room, after: 0, group: { rev: 2, name, description }, messages: [{ ...wire(ana, { text: 'Welcome' }), seq: 1, num: 1 }],
        members: [{ address: ana, displayName: 'Ana Sousa', read: 1, role: 'owner' }, { address: `bo@${other.address}`, displayName: 'Bo Lindqvist', read: 0, role: 'member' },
          { address: `${to}@${hearth}`, displayName: '', read: 0, role: 'member' }] })
    },
    // share has Ana share a file with somebody here (what a link of this
    // server opens stands in for it): the share's number there is id.
    share: (to: string, id: string, name: string, token: string) => post('/shares', { shareWith: `${to}@${hearth}`, name, providerId: id, owner: ana, ownerDisplayName: 'Ana Sousa',
      sender: ana, senderDisplayName: 'Ana Sousa', shareType: 'user', resourceType: 'file',
      protocol: { name: 'webdav', webdav: { uri: `${hearth}/public.php/webdav/`, sharedSecret: token, permissions: ['read'] } } }),
    // say has Ana write in the chat her server keeps, or send what else a
    // message can be.
    say: async (what: string | object) => {
      const after = t.messages.length
      t.messages.push(wire(ana, typeof what === 'string' ? { text: what } : what))
      await post('/talk/update', update(after))
    },
    // answer has Ana accept or decline a chat asked for from here.
    answer: (room: number, how: 'SHARE_ACCEPTED' | 'SHARE_DECLINED') => post('/notifications', { notificationType: how, resourceType: 'hearth-talk', providerId: String(room),
      notification: { message: how, file: { providerId: String(room) }, user: ana, displayName: 'Ana Sousa', account: ana } }),
    // written has Ana write in a chat numbered here.
    written: (room: number, text: string) => {
      const { kind, client, payload } = wire(ana, { text })
      return post('/talk/say', { room, from: ana, after: 0, message: { kind, client, payload } })
    },
  }
}
