// Kerberos sign-in in real browsers (Maintainer, 2026-12-07: "prove" it): a
// real MIT KDC in Docker (internal/kerberos/kdctest), a ticket in a
// credential cache as a Linux computer joined to the realm has after its
// sign-in, and Chromium and Firefox set up as an administrator sets them
// (Chromium's AuthServerAllowlist as its command-line switch; Firefox's
// network.negotiate-auth.trusted-uris). Opening the sign-in page signs in
// with no password typed and no stand-in: the browsers' own Negotiate,
// through MIT's GSS-API library, answers Hearth's 401.
//
// Runs only as --project kerberos-real (on the test machine: it builds and starts
// containers); every other project skips it and says so. Windows and
// macOS joined computers stay unproven.
import { execFileSync } from 'node:child_process'
import { mkdtempSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { chromium, expect, firefox, test, type Browser } from '@playwright/test'
import { adminPassword, api, makeUser, signedIn, unique } from './helpers'

const notHere = 'needs Docker and a real KDC: run as --project kerberos-real (the test runner playwright WORKTREE kerberos-real.spec.ts --project kerberos-real)'

const realm = 'TEST.HEARTH'
const userPassword = 'kerberos-browser-password'
const kdcDir = '../internal/kerberos/kdctest'
let container = ''
let env: Record<string, string> = {}
let name = ''

const docker = (...args: string[]) => execFileSync('docker', args, { encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] })

// freePort is a port nothing listens on, for the KDC on the host network.
const freePort = () => new Promise<number>((done) => {
  const s = createServer().listen(0, '127.0.0.1', () => { const p = (s.address() as { port: number }).port; s.close(() => done(p)) })
})

test.beforeAll(async ({ baseURL }, info) => {
  test.skip(info.project.name !== 'kerberos-real', notHere)
  test.setTimeout(10 * 60_000)
  name = unique(info, 'krbb')
  await makeUser(baseURL!, name)
  // The KDC's image (the Go test's: same Dockerfile and scripts), then
  // the realm with this user and Hearth's service HTTP/localhost.
  const image = 'hearth-test-kdc:browser'
  docker('build', '-q', '-t', image, kdcDir)
  const port = await freePort()
  container = `hearth-test-kdc-browser-${Date.now().toString(36)}`
  docker('run', '-d', '--rm', '--network', 'host', '--name', container, '-e', `REALM=${realm}`, '-e', `KDC_PORT=${port}`,
    '-e', 'SERVICE_HOST=localhost', '-e', `USERS=${name}:${userPassword}`, image)
  await expect.poll(() => { try { docker('exec', container, 'test', '-f', '/srv/ready'); return true } catch { return false } }, { timeout: 60_000 }).toBe(true)
  // The computer's sign-in: kinit, as a joined Linux computer's login
  // does (SSSD), into a cache the browsers are given with the realm's
  // krb5.conf.
  await expect.poll(() => {
    try { docker('exec', container, 'sh', '-c', `echo ${userPassword} | kinit ${name} >/dev/null`); return true } catch { return false }
  }, { timeout: 30_000 }).toBe(true)
  const dir = mkdtempSync(join(tmpdir(), 'krb-browser-'))
  writeFileSync(join(dir, 'krb5.conf'), docker('exec', container, 'cat', '/etc/krb5.conf'))
  writeFileSync(join(dir, 'cc'), Buffer.from(docker('exec', container, 'base64', '-w0', '/tmp/krb5cc_0').trim(), 'base64'))
  env = { ...process.env as Record<string, string>, KRB5_CONFIG: join(dir, 'krb5.conf'), KRB5CCNAME: `FILE:${join(dir, 'cc')}` }
  // Kerberos on, tried as the page opens.
  const admin = await api(baseURL!, 'admin', adminPassword())
  const keytab = docker('exec', container, 'base64', '-w0', '/srv/http.keytab').trim()
  await admin.call('PUT', '/admin/kerberos', { enabled: true, realm, spn: `HTTP/localhost@${realm}`, mapping: 'username', unknown: 'refuse', strong: false, silent: true, keytab })
  await admin.dispose()
})

test.afterAll(async ({ baseURL }) => {
  if (!container) return
  try { docker('rm', '-f', container) } catch { /* gone already */ }
  const admin = await api(baseURL!, 'admin', adminPassword())
  await admin.call('PUT', '/admin/kerberos', { enabled: false, realm: '', spn: '', mapping: 'username', unknown: 'refuse', strong: false, silent: false, clearKeytab: true })
  await admin.dispose()
})

// opens is the proof in one browser: the sign-in page signs in by itself,
// as the joined computer's user, with nothing typed.
async function opens(browser: Browser, baseURL: string) {
  try {
    const page = await (await browser.newContext({ baseURL })).newPage()
    await page.goto('/')
    await signedIn(page)
    const me = await page.evaluate(() => fetch('/api/v1/auth/me').then((r) => r.json()))
    expect(me.user.username).toBe(name)
    expect(me.kerberos).toBe(true)
  } finally {
    await browser.close()
  }
}

test('Chromium with AuthServerAllowlist signs in with the computer\'s ticket', async ({ baseURL }) => {
  await opens(await chromium.launch({ args: ['--auth-server-allowlist=localhost'], env }), baseURL!)
})

test('Firefox with network.negotiate-auth.trusted-uris signs in with the computer\'s ticket', async ({ baseURL }) => {
  await opens(await firefox.launch({
    env,
    // localhost has no dot: Firefox wants allow-non-fqdn for it too.
    firefoxUserPrefs: { 'network.negotiate-auth.trusted-uris': 'localhost', 'network.negotiate-auth.allow-non-fqdn': true },
  }), baseURL!)
})
