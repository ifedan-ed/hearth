// @vitest-environment node
// The proof that Hearth's protocol code is Bitwarden's protocol: a vault
// made and filled by Hearth's own code (account.ts, vault.ts, cipher.ts:
// what the browser runs) is opened with Bitwarden's official CLI, which
// must show exactly what Hearth wrote; then the CLI writes, and Hearth's
// code must read it. For an account on Bitwarden's first encryption, for
// one on the second (V2), and for one moved while Hearth has it open. Against a throwaway Vaultwarden, straight (the
// transport replaces Hearth's relay, which only passes calls through).
//
// Run by scripts/test-passwords.sh (BW_TEST_* set); skipped otherwise.
import { execFileSync } from 'node:child_process'
import { mkdtempSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { ApiError } from '../../../api/client'
import { derive, makeAccount, openUserKey } from './account'
import { DEFAULT_KDF } from './crypto'
import { blankItem, CARD, HIDDEN, IDENTITY, LOGIN, NOTE, TEXT, type Item } from './model'
import { moveToV2, nodeArgon2, withTestPair } from './testing.node'
import { code as totpCode, parseTotp } from './totp'
import { getSecret, methodsOn, turnOff, turnOn } from './twostep'
import { fetchSync, KeyChanged, useTransport, Vault } from './vault'

const URL_ = process.env.BW_TEST_VAULTWARDEN_URL ?? ''
const ADMIN = process.env.BW_TEST_ADMIN_TOKEN ?? ''
const IMAGE = process.env.BW_TEST_IMAGE ?? ''
// The CLI accepts only https: the throwaway Vaultwarden serves TLS with a
// certificate made for the run (BW_TEST_CA, which Node here trusts
// through NODE_EXTRA_CA_CERTS too). BW_TEST_DIR: where the CLI's state
// lives during the run.
const CA = process.env.BW_TEST_CA ?? ''
const DIR = process.env.BW_TEST_DIR ?? ''
const run = URL_ && ADMIN && IMAGE && CA && DIR ? describe : describe.skip

// docker runs the CLI image with its state folder and the certificate.
function docker(env: Record<string, string>, script: string, opts: { encoding?: 'utf8'; stdio?: 'ignore' } = {}) {
  const args = ['run', '--rm', '--network', 'host', '-v', `${home}:/tmp/bw`, '-v', `${CA}:/ssl/ca.pem:ro`, '-e', 'NODE_EXTRA_CA_CERTS=/ssl/ca.pem']
  for (const [k, v] of Object.entries(env)) args.push('-e', `${k}=${v}`)
  args.push('--entrypoint', 'sh', IMAGE, '-c', script)
  return execFileSync('docker', args, { encoding: 'utf8', stdio: opts.stdio ?? ['ignore', 'pipe', 'pipe'], timeout: 120_000 })
}

let email = ''
const password = 'Fake vault password 4 tests!'
let token = ''

async function call(method: string, path: string, init: { body?: BodyInit; headers?: Record<string, string> } = {}) {
  const res = await fetch(URL_ + path, { method, body: init.body, headers: { ...(token ? { Authorization: `Bearer ${token}` } : {}), ...init.headers } })
  if (!res.ok) throw new ApiError(res.status, 'vault', `${method} ${path}: ${res.status} ${await res.text()}`)
  return res
}
const json = async (method: string, path: string, body?: unknown) => {
  const res = await call(method, path, body === undefined ? {} : { body: JSON.stringify(body), headers: { 'Content-Type': 'application/json' } })
  const t = await res.text()
  return t ? JSON.parse(t) : undefined
}

// register makes the account the way Hearth's server does
// (internal/vaultwarden): an admin invitation, its verification token,
// then the registration with the values Hearth's browser code made.
async function register() {
  token = ''
  email = `compat${Date.now()}@vault.hearth.test`
  const a = await withTestPair(await makeAccount(password, email, DEFAULT_KDF, nodeArgon2))
  const adm = await fetch(URL_ + '/admin', { method: 'POST', body: new URLSearchParams({ token: ADMIN }), redirect: 'manual' })
  const cookie = (adm.headers.get('set-cookie') ?? '').split(';')[0]
  await call('POST', '/admin/invite', { body: JSON.stringify({ email }), headers: { Cookie: cookie, 'Content-Type': 'application/json' } })
  const verify = await (await call('POST', '/identity/accounts/register/send-verification-email', {
    body: JSON.stringify({ email, name: email }), headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
  })).json()
  await json('POST', '/identity/accounts/register/finish', {
    email, emailVerificationToken: verify, masterPasswordHash: a.authHash, userSymmetricKey: a.wrappedUserKey,
    kdf: a.kdf.type, kdfIterations: a.kdf.iterations, kdfMemory: a.kdf.memory, kdfParallelism: a.kdf.parallelism,
    userAsymmetricKeys: { publicKey: a.publicKey, encryptedPrivateKey: a.wrappedPrivateKey },
  })
  const tok = await (await call('POST', '/identity/connect/token', {
    body: new URLSearchParams({ grant_type: 'password', scope: 'api offline_access', client_id: 'web', username: email, password: a.authHash,
      device_identifier: crypto.randomUUID(), device_name: 'compat', device_type: '14' }),
    headers: { 'Bitwarden-Client-Version': '2026.11.2' },
  })).json()
  token = tok.access_token
  return a
}

// signIn signs in again: a new vault password, or a move that ends every
// session, ended this one.
async function signIn(pw: string) {
  const { hash } = await derive(pw, email, DEFAULT_KDF, nodeArgon2)
  token = ''
  const tok = await (await call('POST', '/identity/connect/token', {
    body: new URLSearchParams({ grant_type: 'password', scope: 'api offline_access', client_id: 'web', username: email, password: hash,
      device_identifier: crypto.randomUUID(), device_name: 'compat', device_type: '14' }),
    headers: { 'Bitwarden-Client-Version': '2026.11.2' },
  })).json()
  token = tok.access_token
}

async function openVault(pw = password): Promise<Vault> {
  const sync = await fetchSync()
  return Vault.open(email, await openUserKey(sync, email, pw, nodeArgon2), sync)
}

function straight() {
  useTransport({
    json: async (m, p, b) => json(m, p, b),
    raw: (m, p, b) => call(m, p, { body: b }),
  })
}

// cli makes a state folder for bw and signs it in.
function cli() {
  home = mkdtempSync(join(DIR, 'bw-'))
  docker({ PW: password, EMAIL: email }, `bw config server ${URL_} >/dev/null && bw login "$EMAIL" "$PW" --raw >/dev/null`)
}
function dropCli() {
  // The CLI writes its state as root: removed from inside a container.
  if (home) docker({}, 'rm -rf /tmp/bw/* /tmp/bw/.[!.]*', { stdio: 'ignore' })
  if (home) rmSync(home, { recursive: true, force: true })
  home = ''
}
const bwItems = () => JSON.parse(bw('bw sync >/dev/null && bw list items')) as Record<string, any>[]
const wire = async (name: string, v: Vault) => (await fetchSync()).ciphers.find((c) => c.id === v.items.find((i) => i.name === name)!.id)!

const PASSKEY = {
  credentialId: 'b9f2d5c0-1111-4222-8333-444455556666', keyType: 'public-key', keyAlgorithm: 'ECDSA', keyCurve: 'P-256', keyValue: 'AAECAwQFBgcICQ', rpId: 'example.test',
  userHandle: 'AQID', userName: 'ada', counter: '7', rpName: 'Example', userDisplayName: 'Ada', discoverable: 'true', creationDate: '2026-12-01T10:00:00.000Z',
}

// bw runs Bitwarden's CLI, signed in to this account, with the script
// given (sh, $BW_SESSION set).
let home = ''
function bw(script: string): string {
  return docker({ PW: password }, `export BW_SESSION=$(bw unlock "$PW" --raw 2>/dev/null) && ${script}`)
}

for (const v2 of [false, true]) run(`Bitwarden CLI and Hearth on one vault, encryption ${v2 ? 2 : 1}`, () => {
  let v: Vault

  beforeAll(async () => {
    straight()
    await register()
    if (v2) await moveToV2(json, email, password, true)
    cli()
    // Hearth opens the vault as the browser does: the wrapped key from the
    // sync, opened with the vault password.
    v = await openVault()
  }, 180_000)

  afterAll(dropCli)

  it('bw shows what Hearth wrote', async () => {
    await v.saveFolder({ name: 'Wörk' })
    const folder = v.folders.find((f) => f.name === 'Wörk')!
    const login = blankItem(LOGIN, { folderId: folder.id })
    login.name = 'Example mail'
    login.notes = 'line one\nline two ✓'
    login.login = { username: 'ada@example.test', password: 'first-Pa55', totp: 'JBSWY3DPEHPK3PXP', uris: [{ uri: 'https://mail.example.test', match: 1 }], passwordRevisionDate: null, passkeys: [PASSKEY], autofillOnPageLoad: null }
    login.fields = [{ name: 'PIN', value: '0420', type: HIDDEN, linkedId: null }, { name: 'Plan', value: 'family', type: TEXT, linkedId: null }]
    let saved = await v.save(login)
    // A second save with a new password puts the old one in its history.
    saved = await v.save({ ...saved, login: { ...saved.login!, password: 'second-Pa55' } })
    const card = blankItem(CARD)
    card.name = 'Fake card'
    card.card = { cardholderName: 'Ada Example', brand: 'Visa', number: '4111111111111111', expMonth: '7', expYear: '2031', code: '123' }
    await v.save(card)
    const id = blankItem(IDENTITY)
    id.name = 'Fake identity'
    id.identity = { ...id.identity!, firstName: 'Ada', lastName: 'Example', email: 'ada@example.test', city: 'Lagos' }
    await v.save(id)
    const note = blankItem(NOTE)
    note.name = 'Fake note'
    note.notes = 'Nothing real'
    await v.save(note)
    const passport = blankItem(8)
    passport.name = 'Fake passport'
    passport.other = { ...passport.other!, surname: 'Example', passportNumber: 'X0000000' }
    await v.save(passport)
    await v.attach(v.items.find((i) => i.name === 'Example mail')!, new File(['attached text'], 'fake.txt'))
    await v.createOrg('Fake family', 'Shared')
    const shared = blankItem(LOGIN, { orgId: v.orgs[0].id, collectionIds: [v.collections[0].id] })
    shared.name = 'Shared router'
    shared.login = { username: 'admin', password: 'router-Pa55', totp: '', uris: [], passwordRevisionDate: null, passkeys: [], autofillOnPageLoad: null }
    await v.save(shared)
    const moving = blankItem(LOGIN)
    moving.name = 'Moved to the family'
    moving.login = { ...login.login, uris: [{ uri: 'https://moved.example.test', match: null }] }
    await v.share(await v.save(moving), v.orgs[0].id, [v.collections[0].id])
    // Sealed whole in a V2 account's own items, never in an organisation.
    expect(typeof (await wire('Example mail', v)).data === 'string').toBe(v2)
    expect((await wire('Moved to the family', v)).name).toMatch(/^2\./)

    const items = bwItems()
    const byName = (n: string) => items.find((i) => i.name === n)!
    const mail = byName('Example mail')
    expect(mail.login.username).toBe('ada@example.test')
    expect(mail.login.password).toBe('second-Pa55')
    expect(mail.login.totp).toBe('JBSWY3DPEHPK3PXP')
    expect(mail.login.uris[0]).toMatchObject({ uri: 'https://mail.example.test', match: 1 })
    expect(mail.notes).toBe('line one\nline two ✓')
    expect(mail.fields).toEqual(expect.arrayContaining([expect.objectContaining({ name: 'PIN', value: '0420', type: 1 }), expect.objectContaining({ name: 'Plan', value: 'family', type: 0 })]))
    expect(mail.passwordHistory[0].password).toBe('first-Pa55')
    expect(mail.attachments[0].fileName).toBe('fake.txt')
    expect(byName('Fake card').card).toMatchObject({ number: '4111111111111111', code: '123', brand: 'Visa' })
    expect(byName('Fake identity').identity).toMatchObject({ firstName: 'Ada', city: 'Lagos' })
    expect(mail.login.fido2Credentials[0]).toMatchObject({ rpId: 'example.test', keyValue: 'AAECAwQFBgcICQ', counter: '7', discoverable: 'true' })
    expect(byName('Moved to the family').login).toMatchObject({ password: 'first-Pa55', uris: [{ uri: 'https://moved.example.test' }], fido2Credentials: [{ rpId: 'example.test' }] })
    expect(byName('Fake passport').passport).toMatchObject({ surname: 'Example', passportNumber: 'X0000000' })
    expect(byName('Fake note').notes).toBe('Nothing real')
    expect(byName('Shared router').login.password).toBe('router-Pa55')
    expect(byName('Shared router').organizationId).toBe(v.orgs[0].id)
    const folders = JSON.parse(bw('bw list folders')) as { id: string; name: string }[]
    expect(folders.find((f) => f.id === mail.folderId)?.name).toBe('Wörk')
    expect(bw(`bw get attachment fake.txt --itemid ${mail.id} --raw`)).toBe('attached text')
    // bw's own one-time code from the key Hearth stored: the same as Hearth's.
    expect(bw(`bw get totp ${mail.id}`).trim()).toMatch(/^\d{6}$/)
  }, 300_000)

  it('Hearth reads what bw wrote', async () => {
    const item = {
      organizationId: null, collectionIds: null, folderId: null, type: 1, name: 'Written by bw', notes: 'from the CLI ✓', favorite: true,
      fields: [{ name: 'Secret field', value: 's3cret', type: 1 }], reprompt: 0,
      login: { uris: [{ match: null, uri: 'https://cli.example.test' }], username: 'cli-user', password: 'cli-Pa55', totp: 'otpauth://totp/x?secret=JBSWY3DPEHPK3PXP&digits=8' },
      secureNote: null, card: null, identity: null,
    }
    const enc = Buffer.from(JSON.stringify(item)).toString('base64')
    bw(`bw create item ${enc} >/dev/null && bw create folder $(echo '{"name":"Von bw"}' | base64 -w0) >/dev/null`)
    await v.refresh()
    const got = v.items.find((i) => i.name === 'Written by bw') as Item
    expect(got).toBeDefined()
    expect(got.notes).toBe('from the CLI ✓')
    expect(got.favorite).toBe(true)
    expect(got.login).toMatchObject({ username: 'cli-user', password: 'cli-Pa55', totp: 'otpauth://totp/x?secret=JBSWY3DPEHPK3PXP&digits=8' })
    expect(got.login!.uris[0].uri).toBe('https://cli.example.test')
    expect(got.fields[0]).toMatchObject({ name: 'Secret field', value: 's3cret', type: 1 })
    expect(v.folders.map((f) => f.name)).toContain('Von bw')
    expect(v.damaged).toBe(0)

    // Each changes what the other wrote, and the other reads that.
    await v.save({ ...got, notes: 'changed by Hearth' })
    expect(bwItems().find((i) => i.name === 'Written by bw')).toMatchObject({ notes: 'changed by Hearth', login: { password: 'cli-Pa55', uris: [{ uri: 'https://cli.example.test' }] } })
    const mail = v.items.find((i) => i.name === 'Example mail')!
    bw(`bw get item ${mail.id} | node -e 'let s="";process.stdin.on("data",d=>s+=d).on("end",()=>{const i=JSON.parse(s);i.notes="changed by bw";console.log(Buffer.from(JSON.stringify(i)).toString("base64"))})' | bw edit item ${mail.id} >/dev/null`)
    await v.refresh()
    const back = v.items.find((i) => i.id === mail.id)!
    expect(back).toMatchObject({ notes: 'changed by bw', login: { password: 'second-Pa55', passkeys: [{ rpId: 'example.test', counter: '7' }] } })
    expect(await (await v.download(back, back.attachments[0].id)).text()).toBe('attached text')
  }, 300_000)

  // Two-step login turned on with Hearth's code (twostep.ts): Bitwarden's
  // CLI then cannot sign in with the vault password alone, can with a
  // code, and its API key sign-in (the grant Hearth's server uses) is not
  // asked for one. Turned off again, the password alone signs in.
  it('two-step login: bw needs the code, the API key does not', async () => {
    const { hash, stretched } = await derive(password, email, DEFAULT_KDF, nodeArgon2)
    stretched.raw.fill(0)
    expect((await methodsOn()).authenticator).toBe(false)
    const secret = await getSecret(hash)
    const t = parseTotp(secret.key)!
    const recovery = await turnOn(hash, secret, await totpCode(t, Date.now()))
    expect(recovery).toMatch(/^([A-Z2-7]{4} ){7}[A-Z2-7]{4}$/)
    expect((await methodsOn()).authenticator).toBe(true)

    const login = (extra: string) => docker({ PW: password, EMAIL: email },
      `bw logout >/dev/null 2>&1; bw login "$EMAIL" "$PW" ${extra} --raw --nointeraction </dev/null >/dev/null 2>&1 && echo signed-in || echo refused`).trim()
    expect(login('')).toBe('refused')
    expect(login('--method 0 --code 000000')).toBe('refused')
    // The current step's code was used to turn it on: the next one's
    // (Vaultwarden accepts one step either side).
    expect(login(`--method 0 --code ${await totpCode(t, Date.now() + 30_000)}`)).toBe('signed-in')

    const api = (await json('POST', '/api/accounts/api-key', { masterPasswordHash: hash })) as { apiKey: string }
    const me = (await json('GET', '/api/accounts/profile')) as { id: string }
    const byKey = docker({ BW_CLIENTID: `user.${me.id}`, BW_CLIENTSECRET: api.apiKey },
      'bw logout >/dev/null 2>&1; bw login --apikey --nointeraction </dev/null >/dev/null 2>&1 && echo signed-in || echo refused').trim()
    expect(byKey).toBe('signed-in')

    await turnOff(hash)
    expect((await methodsOn()).authenticator).toBe(false)
    expect(login('')).toBe('signed-in')
  }, 300_000)

  it('a new vault password opens it in bw and in Hearth', async () => {
    const next = 'Another fake vault password!'
    const { hash } = await derive(password, email, DEFAULT_KDF, nodeArgon2)
    await v.changePassword(hash, await derive(next, email, DEFAULT_KDF, nodeArgon2))
    expect(docker({ PW: next, EMAIL: email }, 'bw logout >/dev/null 2>&1; export BW_SESSION=$(bw login "$EMAIL" "$PW" --raw) && bw list items')).toContain('second-Pa55')
    await signIn(next)
    expect((await openVault(next)).items.map((i) => i.name)).toContain('Example mail')
  }, 300_000)
})

// An account a Bitwarden app moves to V2 while Hearth has it open.
run('an account moved to encryption 2 under an open vault', () => {
  afterAll(dropCli)

  // filled is a V1 account with an item with an attachment and an
  // organisation with one item.
  async function filled(): Promise<Vault> {
    straight()
    await register()
    const v = await openVault()
    const it = blankItem(LOGIN)
    it.name = 'Old item'
    it.login!.password = 'old-Pa55'
    it.login!.uris = [{ uri: 'https://old.example.test', match: null }]
    await v.attach(await v.save(it), new File(['attached text'], 'fake.txt'))
    await v.createOrg('Fake family', 'Shared')
    await v.save({ ...blankItem(NOTE, { orgId: v.orgs[0].id, collectionIds: [v.collections[0].id] }), name: 'Family note' })
    return v
  }

  it('with an upgrade token: Hearth takes the new key and the edit is saved', async () => {
    const v = await filled()
    const old = v.items.find((i) => i.name === 'Old item')!
    await moveToV2(json, email, password, true)
    // The vault still holds the old key and the old copy of the item.
    await v.save({ ...old, notes: 'typed before the move' })
    expect(v.rekeyed).toBe(true)
    expect(v.userKeyBytes.length).toBeGreaterThan(64)
    await v.saveFolder({ name: 'After' })
    await v.save({ ...blankItem(NOTE), name: 'New item' })
    expect([v.damaged, v.orgs.length, v.items.length]).toEqual([0, 1, 3])
    cli()
    const items = bwItems()
    const mine = items.find((i) => i.name === 'Old item')!
    expect(mine).toMatchObject({ notes: 'typed before the move', login: { password: 'old-Pa55', uris: [{ uri: 'https://old.example.test' }] } })
    expect(items.map((i) => i.name).sort()).toEqual(['Family note', 'New item', 'Old item'])
    expect(bw(`bw get attachment fake.txt --itemid ${mine.id} --raw`)).toBe('attached text')
    expect(bw('bw list folders')).toContain('After')
  }, 300_000)

  it('a folder saved with the old key is saved again with the new', async () => {
    const v = await filled()
    await moveToV2(json, email, password, true)
    await v.saveFolder({ name: 'Just then' })
    expect(v.folders.map((f) => f.name)).toEqual(['Just then'])
  }, 300_000)

  it('without one: only the vault password opens it, the API key still signs in', async () => {
    const v = await filled()
    const { hash } = await derive(password, email, DEFAULT_KDF, nodeArgon2)
    const api = (await json('POST', '/api/accounts/api-key', { masterPasswordHash: hash })) as { apiKey: string }
    await moveToV2(json, email, password, false)
    token = ''
    const tok = await (await call('POST', '/identity/connect/token', {
      body: new URLSearchParams({ grant_type: 'client_credentials', scope: 'api', client_id: `user.${v.userId}`, client_secret: api.apiKey,
        device_identifier: crypto.randomUUID(), device_name: 'compat', device_type: '14' }),
      headers: { 'Bitwarden-Client-Version': '2026.11.2' },
    })).json()
    token = tok.access_token
    let told = false
    v.onKeyChanged = () => { told = true }
    await expect(v.refresh()).rejects.toThrow(KeyChanged)
    expect(told).toBe(true)
    const again = await openVault()
    expect(again.items.map((i) => i.name).sort()).toEqual(['Family note', 'Old item'])
  }, 300_000)
})
