// scripts/calls-rig/client.mjs: one rig participant. Serves page.html on localhost (a secure context,
// so the stand-in camera and microphone work), opens it in Chromium and
// writes the page's log as JSON lines. Usage: node client.mjs IDENTITY URL
import { chromium } from 'playwright'
import http from 'node:http'
import fs from 'node:fs'
import crypto from 'node:crypto'
const [identity, url] = process.argv.slice(2)
const b64 = (x) => Buffer.from(x).toString('base64url')
function mint() {
  const now = Math.floor(Date.now() / 1000)
  const body = b64(JSON.stringify({ alg: 'HS256', typ: 'JWT' })) + '.' + b64(JSON.stringify({ iss: process.env.RIG_KEY || 'rig', sub: identity, name: identity, nbf: now - 10, exp: now + 300,
    video: { room: 'rig', roomJoin: true, canPublish: true, canSubscribe: true, canPublishData: true } }))
  return body + '.' + crypto.createHmac('sha256', process.env.RIG_SECRET).update(body).digest('base64url')
}
http.createServer((q, s) => {
  const f = q.url === '/lk.js' ? '/rig/lk.js' : '/rig/page.html'
  s.writeHead(200, { 'content-type': f.endsWith('.js') ? 'text/javascript' : 'text/html' }); s.end(fs.readFileSync(f))
}).listen(Number(process.env.RIG_PORT || 8080), '127.0.0.1')
const browser = await chromium.launch({ args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream', '--autoplay-policy=no-user-gesture-required'] })
const page = await browser.newPage()
await page.exposeFunction('mint', mint)
page.on('console', (m) => m.type() === 'error' && console.log(JSON.stringify({ t: Date.now(), ev: 'console', msg: m.text().slice(0, 200) })))
await page.goto(`http://localhost:${process.env.RIG_PORT || 8080}/`)
await page.evaluate((u) => { window.start(u) }, url)
for (;;) {
  await new Promise((r) => setTimeout(r, 500))
  for (const l of await page.evaluate(() => window.take())) console.log(JSON.stringify(l))
}
