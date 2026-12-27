// A stand-in for another Hearth whose person, Ana Sousa, has an Encrypted
// chat with somebody here (docs/talk-servers.md, "Encrypted chats"): her
// device is Hearth's own core, run in Node, so what the browser sends must
// open there, and what she writes must open in the browser. The chat is
// numbered here (asked for by her) or on the Hearth under test (joined).
import { randomBytes } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

import { initSync, WasmTalk } from '../src/crypt/pkg/hearth_crypt_wasm.js'
import { sealingNumber } from '../src/screens/talk/farnumbers'
import { callHost, type Act } from './other-calls'
import { hearthTalk, otherServer, signing } from './other-server'

type Wrap = { gen?: number; to: string; wrap: string }
type Generation = { gen: number; from?: string; number: number; pgen: number; commitment: string; signature: string; wraps?: Wrap[] }
type Message = { seq: number; num: number; at: string; from: string; kind: number; ref?: number; client: string; body: string; media?: string }
type Member = { address: string; number?: number }
type Update = { room: number; after: number; gen?: number; keys?: number; members?: Member[]; generations?: Generation[]; wraps?: Wrap[]; messages?: Message[] }

const bytes = (s: string) => new Uint8Array(Buffer.from(s, 'base64'))
const text64 = (b: Uint8Array) => Buffer.from(b).toString('base64')

export async function encryptedServer(hearth: string) {
  initSync({ module: readFileSync(fileURLToPath(new URL('../src/crypt/pkg/hearth_crypt_wasm_bg.wasm', import.meta.url))) })
  const { jwks, post } = signing(hearth)
  const unlock = new Uint8Array(randomBytes(32))
  // room: the chat's number on its host; number: its sealing number; me and
  // ben: the two people's numbers there.
  const t = { away: false, room: Math.floor(Math.random() * 1e9) + 1, number: 0, me: 501, ben: 502, ours: true, gen: 0,
    generations: [] as Generation[], wraps: [] as Wrap[], messages: [] as Message[], files: [] as Buffer[] }
  const id = JSON.parse(new WasmTalk(1).createIdentity(unlock, 1, 1)) as { public: string; sealed: string }
  let ring: WasmTalk
  let theirs = ''
  let benAt = ''
  // keyring makes Ana's device for the chat, by her number in it.
  const keyring = (host: string) => sealingNumber(host, t.room).then((n) => {
    t.number = n
    ring = new WasmTalk(t.me)
    ring.openIdentity(unlock, bytes(id.sealed), bytes(id.public), 1, 1)
    if (theirs) ring.addSigner(t.ben, 1, bytes(theirs).subarray(5 + 1216))
  })
  const know = async () => {
    const got = JSON.parse(await post('/talk/keys', { server: other.address, people: [benAt] })) as { people: Array<{ keys: Array<{ public: string }> }> }
    theirs = got.people[0].keys[0].public
    ring.addSigner(t.ben, 1, bytes(theirs).subarray(5 + 1216))
  }
  const take = (g: Generation, wraps: Wrap[]) => {
    const mine = wraps.find((w) => w.to === ana)!
    ring.openGeneration(bytes(mine.wrap), t.number, g.gen, g.number, g.pgen, bytes(g.commitment), bytes(g.signature))
    t.gen = g.gen
  }
  const calls = callHost()
  const update = (after: number) => ({ server: other.address, room: t.room, after, ...calls.told(), gen: t.gen, keys: t.wraps.length, generations: t.generations, wraps: t.wraps, messages: t.messages.slice(after),
    members: [{ address: ana, displayName: 'Ana Sousa', read: 0, number: t.me }, { address: benAt, displayName: '', read: 0, number: t.ben }] })
  const other = await otherServer({
    '/ocm/jwks': jwks,
    '/ocm/talk/keys': (body) => ({ people: (JSON.parse(body) as { people: string[] }).people.includes(ana)
      ? [{ address: ana, account: ana, displayName: 'Ana Sousa', keys: [{ pgen: 1, public: id.public }] }] : [] }),
    '/ocm/talk/say': (body) => {
      if (t.away) return false
      const { from, after, message, generation: g, call } = JSON.parse(body) as { from: string; after: number; message?: Omit<Message, 'seq' | 'num' | 'at' | 'from'>; generation?: Generation; call?: Act }
      if (g) {
        take(g, g.wraps!)
        t.wraps.push(...g.wraps!.filter((w) => w.to === from).map((w) => ({ ...w, gen: g.gen })))
        t.generations.push({ ...g, from, wraps: undefined })
      }
      if (call) return { token: calls.act(from, call), update: update(after) }
      if (!message) return { update: update(after) }
      let m = t.messages.find((x) => x.client === message.client)
      const again = !!m
      if (!m) t.messages.push(m = { ...message, from, seq: t.messages.length + 1, num: t.messages.length + 1, at: new Date().toISOString() })
      return { sent: { seq: m.seq, at: m.at, again }, update: update(after) }
    },
    // What the Hearth under test tells of a chat it numbers.
    '/ocm/talk/update': (body) => {
      const u = JSON.parse(body) as Update
      for (const m of u.members ?? []) if (m.number && m.address === benAt) t.ben = m.number
      if (u.generations?.length) {
        ring.addSigner(t.ben, 1, bytes(theirs).subarray(5 + 1216))
        for (const g of u.generations) if (g.gen > t.gen) take(g, u.wraps!.filter((w) => w.gen === g.gen))
      }
      t.messages.push(...(u.messages ?? []).filter((m) => m.seq > t.messages.length))
      return { seq: t.messages.length, gen: t.gen, keys: u.keys }
    },
    '/ocm/talk/attach': (_, b) => ({ id: t.files.push(b) }),
    '/ocm/talk/file': (body) => t.files[(JSON.parse(body) as { file: number }).file - 1],
  }, hearthTalk({ 'hearth-talk': '/ocm/talk', 'hearth-talk-encrypted': '/ocm/talk' }))
  const ana = `ana@${other.address}`
  // sealed is what Ana's device makes of a payload.
  const sealed = (payload: object) => {
    const client = new Uint8Array(randomBytes(16))
    return { kind: 1, client: text64(client), body: text64(ring.seal(1, t.number, t.gen, 0, client, new TextEncoder().encode(JSON.stringify({ v: 1, ...payload })))) }
  }
  return {
    ...other, ana, state: t, calls,
    // told says how the call is now.
    told: () => post('/talk/update', update(t.messages.length)),
    // ask has Ana ask somebody here for an Encrypted chat.
    ask: async (to: string) => {
      benAt = `${to}@${hearth}`
      await keyring(other.address)
      await post('/shares', { shareWith: benAt, name: 'Chat', providerId: String(t.room), owner: ana, ownerDisplayName: 'Ana Sousa', sender: ana, senderDisplayName: 'Ana Sousa',
        shareType: 'user', resourceType: 'hearth-talk', protocol: { name: 'hearth-talk', 'hearth-talk': { account: ana, encrypted: true } } })
    },
    // say has Ana write in the chat of her server, the first time with its
    // first key.
    say: async (text: string) => {
      const after = t.messages.length
      if (!t.gen) {
        await know()
        const g = JSON.parse(ring.newGeneration(t.number, 1)) as Generation
        t.gen = 1
        t.generations.push({ gen: 1, from: ana, number: t.me, pgen: 1, commitment: g.commitment, signature: g.signature })
        t.wraps.push({ gen: 1, to: benAt, wrap: text64(ring.wrapFor(bytes(theirs), t.number, 1)) })
      }
      t.messages.push({ ...sealed({ text }), from: ana, seq: after + 1, num: after + 1, at: new Date().toISOString() })
      await post('/talk/update', update(after))
    },
    // joins has Ana accept the Encrypted chat somebody here asked her for.
    joins: async (from: string, room: number, number: number) => {
      benAt = `${from}@${hearth}`
      Object.assign(t, { room, me: number, ours: false })
      await post('/notifications', { notificationType: 'SHARE_ACCEPTED', resourceType: 'hearth-talk', providerId: String(room),
        notification: { message: 'SHARE_ACCEPTED', file: { providerId: String(room) }, user: ana, displayName: 'Ana Sousa', account: ana } })
      await keyring(hearth.replace(/^https:\/\//, ''))
      await know()
    },
    // written has Ana write in a chat numbered by the Hearth under test.
    written: (text: string) => post('/talk/say', { room: t.room, from: ana, after: t.messages.length, gen: t.gen, message: sealed({ text }) }),
    // read is what Ana's device reads in the chat.
    read: () => {
      const all = t.messages.map((m) => bytes(m.body))
      const got = JSON.parse(ring.openMany(new Uint8Array(Buffer.concat(all)), Uint32Array.from(all, (b) => b.length))) as Array<{ p?: Record<string, unknown>; e?: string }>
      return got.map((x) => x.p ?? { error: x.e })
    },
  }
}
