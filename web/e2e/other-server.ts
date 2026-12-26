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

export async function otherServer(more: Record<string, (body: string) => unknown> = {}, described: (address: string) => object = () => ({})) {
  let address = ''
  const got: { path: string; body: string }[] = []
  const server = createServer((req, res) => {
    let body = ''
    req.on('data', (b) => { body += b })
    req.on('end', () => {
      const say = (status: number, v: unknown) => { res.writeHead(status, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(v)) }
      const path = req.url ?? ''
      if (path === '/.well-known/ocm') return say(200, { enabled: true, apiVersion: '1.0-proposal1', endPoint: `${address}/ocm`, resourceTypes: [], ...described(address) })
      got.push({ path, body })
      if (more[path]) {
        const answer = more[path](body)
        if (answer !== false) say(200, answer)
      } else say(path === '/ocm/shares' || path === '/ocm/notifications' ? 201 : 404, {})
    })
  })
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok))
  address = `http://127.0.0.1:${(server.address() as AddressInfo).port}`
  return { address, got, closeCalls: () => server.closeAllConnections(), close: () => { server.closeAllConnections(); server.close() } }
}

type FarMessage = { seq: number; num: number; at: string; from: string; kind: number; ref?: number; client: string; payload: string }

// talkServer answers what a chat's servers ask each other (internal/talk
// servers.go). As the chat's own server it keeps messages, each numbered as
// it comes, and stores one sent twice once; away: it answers nothing.
export async function talkServer(hearth: string) {
  const { publicKey, privateKey } = generateKeyPairSync('ed25519')
  const t = { away: false, messages: [] as FarMessage[], room: Math.floor(Math.random() * 1e9) + 1 }
  const wire = (from: string, text: string): FarMessage => ({ seq: t.messages.length + 1, num: t.messages.length + 1, at: new Date().toISOString(), from, kind: 1,
    client: Buffer.from(createHash('sha256').update(text + Math.random()).digest().subarray(0, 16)).toString('base64'), payload: Buffer.from(JSON.stringify({ v: 1, text })).toString('base64') })
  const update = (after: number) => ({ server: other.address, room: t.room, after, messages: t.messages.slice(after) })
  const other = await otherServer({
    '/ocm/jwks': () => ({ keys: [{ ...publicKey.export({ format: 'jwk' }), alg: 'Ed25519', kid: 'test', use: 'sig' }] }),
    '/ocm/talk/say': (body) => {
      if (t.away) return false
      const { from, after, message } = JSON.parse(body) as { from: string; after: number; message?: Omit<FarMessage, 'seq' | 'num' | 'at' | 'from'> }
      if (!message) return { update: update(after) }
      let m = t.messages.find((x) => x.client === message.client)
      const again = !!m
      if (!m) t.messages.push(m = { ...message, from, seq: t.messages.length + 1, num: t.messages.length + 1, at: new Date().toISOString() })
      return { sent: { seq: m.seq, at: m.at, again }, update: update(after) }
    },
    '/ocm/talk/update': (body) => {
      const { after, messages = [] } = JSON.parse(body) as { after: number; messages?: FarMessage[] }
      return { seq: messages.at(-1)?.seq ?? after }
    },
  }, (address) => ({ capabilities: ['http-sig', 'notifications', 'protocol-object'], jwksUri: `${address}/ocm/jwks`,
    resourceTypes: [{ name: 'hearth-talk', shareTypes: ['user'], protocols: { 'hearth-talk': '/ocm/talk' } }] }))
  const ana = `ana@${other.address}`
  // post sends Hearth something, signed as Open Cloud Mesh says (RFC 9421).
  const post = async (path: string, data: unknown) => {
    const url = `${hearth}/ocm${path}`
    const body = JSON.stringify(data)
    const digest = `sha-256=:${createHash('sha256').update(body).digest('base64')}:`
    const params = `("@method" "@target-uri" "content-digest" "content-length");created=${Math.floor(Date.now() / 1000)};keyid="test";tag="ocm"`
    const base = `"@method": POST\n"@target-uri": ${url}\n"content-digest": ${digest}\n"content-length": ${Buffer.byteLength(body)}\n"@signature-params": ${params}`
    const res = await fetch(url, { method: 'POST', body, headers: { 'Content-Type': 'application/json', 'Content-Digest': digest,
      'Signature-Input': `ocm=${params}`, Signature: `ocm=:${sign(null, Buffer.from(base), privateKey).toString('base64')}:` } })
    if (!res.ok) throw new Error(`${path}: ${res.status} ${await res.text()}`)
  }
  return {
    ...other, ana, state: t,
    // ask has Ana ask somebody here to chat.
    ask: (to: string, name = 'Ana Sousa', from = ana) => post('/shares', { shareWith: `${to}@${hearth}`, name: 'Chat', providerId: String(t.room), owner: from, ownerDisplayName: name,
      sender: from, senderDisplayName: name, shareType: 'user', resourceType: 'hearth-talk', protocol: { name: 'hearth-talk', 'hearth-talk': { account: from } } }),
    // say has Ana write in the chat her server keeps.
    say: async (text: string) => {
      const after = t.messages.length
      t.messages.push(wire(ana, text))
      await post('/talk/update', update(after))
    },
    // answer has Ana accept or decline a chat asked for from here.
    answer: (room: number, how: 'SHARE_ACCEPTED' | 'SHARE_DECLINED') => post('/notifications', { notificationType: how, resourceType: 'hearth-talk', providerId: String(room),
      notification: { message: how, file: { providerId: String(room) }, user: ana, displayName: 'Ana Sousa', account: ana } }),
    // written has Ana write in a chat numbered here.
    written: (room: number, text: string) => {
      const { kind, client, payload } = wire(ana, text)
      return post('/talk/say', { room, from: ana, after: 0, message: { kind, client, payload } })
    },
  }
}
