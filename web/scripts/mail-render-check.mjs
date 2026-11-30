// Shows a sent message as mail programs' engines draw it, and checks its
// HTML against the rules Outlook's Word engine and Gmail impose.
//
//   node scripts/mail-render-check.mjs <message.eml> <folder>
//
// The message (as web/e2e/mail-compose.spec.ts saves what the receiving
// mailbox got) is taken apart here: its HTML part, and its inline
// pictures put in place of their cid: references, as a mail program
// does. It is then drawn by Chromium (Gmail and Outlook on the web run in
// it), WebKit (Apple Mail) and Gecko (Thunderbird), each at 800 px, and
// once more the way Gmail serves it (no <head>, no <style>, no classes).
// Screenshots go to <folder>/render-<engine>.png.
//
// What this cannot show: Outlook on Windows draws with Word, which no
// browser imitates; for it the HTML is checked against Word's known
// limits instead (attributes for sizes, fonts on every cell, no layout
// CSS). Real Gmail, Outlook and Apple Mail are not reached from here.
import { readFileSync, writeFileSync, mkdirSync } from 'node:fs'
import { chromium, firefox, webkit } from 'playwright'

const [eml, out] = process.argv.slice(2)
if (!eml || !out) {
  console.error('usage: node scripts/mail-render-check.mjs <message.eml> <folder>')
  process.exit(2)
}
mkdirSync(out, { recursive: true })

/** A MIME entity: its headers (lower-case names) and body. */
function entity(raw) {
  const split = raw.search(/\r?\n\r?\n/)
  const head = raw.slice(0, split).replace(/\r?\n[ \t]+/g, ' ')
  const body = raw.slice(split).replace(/^\r?\n\r?\n/, '')
  const headers = {}
  for (const line of head.split(/\r?\n/)) {
    const i = line.indexOf(':')
    if (i > 0) headers[line.slice(0, i).trim().toLowerCase()] = line.slice(i + 1).trim()
  }
  return { headers, body }
}

/** Every leaf part of a message, depth first. */
function leaves(raw) {
  const e = entity(raw)
  const type = e.headers['content-type'] ?? 'text/plain'
  const boundary = /boundary="?([^";]+)"?/i.exec(type)?.[1]
  if (/^multipart\//i.test(type) && boundary) {
    return e.body.split(`--${boundary}`).slice(1).filter((p) => !p.startsWith('--')).flatMap((p) => leaves(p.replace(/^\r?\n/, '')))
  }
  return [e]
}

function decode(e) {
  const cte = (e.headers['content-transfer-encoding'] ?? '').toLowerCase()
  if (cte === 'base64') return Buffer.from(e.body.replace(/\s+/g, ''), 'base64')
  if (cte === 'quoted-printable') {
    const bytes = e.body.replace(/=\r?\n/g, '').replace(/=([0-9A-F]{2})/gi, (_, h) => String.fromCharCode(parseInt(h, 16)))
    return Buffer.from(bytes, 'latin1')
  }
  return Buffer.from(e.body, 'utf8')
}

const raw = readFileSync(eml, 'utf8')
const parts = leaves(raw)
const htmlPart = parts.find((p) => /^text\/html/i.test(p.headers['content-type'] ?? ''))
const textPart = parts.find((p) => /^text\/plain/i.test(p.headers['content-type'] ?? ''))
if (!htmlPart) throw new Error('no HTML part')
let html = decode(htmlPart).toString('utf8')
for (const p of parts) {
  const cid = p.headers['content-id']?.replace(/^<|>$/g, '')
  if (!cid) continue
  const type = (p.headers['content-type'] ?? 'image/png').split(';')[0]
  html = html.split(`cid:${cid}`).join(`data:${type};base64,${decode(p).toString('base64')}`)
}

// Word's and Gmail's limits, as checks.
const problems = []
const structure = parts.map((p) => (p.headers['content-type'] ?? '').split(';')[0]).join(', ')
if (!/multipart\/related/i.test(raw) && /cid:/.test(decode(htmlPart).toString('utf8'))) problems.push('cid pictures outside multipart/related')
if (!textPart) problems.push('no plain-text part')
for (const m of html.matchAll(/<img\b[^>]*>/gi)) if (!/\swidth="\d+"/.test(m[0])) problems.push(`picture without a width attribute: ${m[0].slice(0, 80)}`)
for (const m of html.matchAll(/<t[dh]\b[^>]*>/gi)) if (!/font-family:/.test(m[0])) problems.push(`table cell without its font (Outlook does not inherit it): ${m[0].slice(0, 80)}`)
for (const m of html.matchAll(/<table\b[^>]*>/gi)) if (!/cellpadding=/.test(m[0]) || !/border=/.test(m[0])) problems.push(`table without border and cellpadding attributes: ${m[0].slice(0, 80)}`)
if (/<style\b/i.test(html)) problems.push('a <style> block (Gmail drops most of it)')
if (/display\s*:\s*(flex|grid)|position\s*:/i.test(html)) problems.push('layout CSS that Outlook ignores')
if (/\sclass="(?!hearth-signature|hearth-quote)/.test(html)) problems.push('a class that carries formatting (mail programs drop classes)')
if (/src="(?!data:|https?:)/.test(html)) problems.push('a picture that points neither inside the message nor to the web')

// Gmail's way of serving it: the body only, no <style>, no classes.
const gmail = html.replace(/<head>[\s\S]*?<\/head>/i, '').replace(/<style[\s\S]*?<\/style>/gi, '').replace(/\sclass="[^"]*"/g, '')
writeFileSync(`${out}/render-message.html`, html)

for (const [name, engine, doc] of [['chromium', chromium, html], ['webkit', webkit, html], ['gecko', firefox, html], ['gmail-like', chromium, gmail]]) {
  const browser = await engine.launch()
  const page = await browser.newPage({ viewport: { width: 800, height: 600 } })
  await page.setContent(doc, { waitUntil: 'load' })
  await page.screenshot({ path: `${out}/render-${name}.png`, fullPage: true })
  await browser.close()
}

console.log(`parts: ${structure}`)
console.log(problems.length ? `problems:\n- ${problems.join('\n- ')}` : 'no problems found against Outlook\'s and Gmail\'s rules')
console.log(`plain text:\n${textPart ? decode(textPart).toString('utf8') : '(none)'}`)
process.exit(problems.length ? 1 : 0)
