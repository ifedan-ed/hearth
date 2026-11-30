// Checks the WebAssembly build from Node (22+, which has WebCrypto): the
// committed vectors open through it, WebCrypto's AES-GCM with the core's
// payload key and nonces gives exactly the core's chunks, and the account,
// wrap, metadata and link functions round-trip. Run by scripts/test-crypt.sh
// after scripts/build-crypt.sh:  node crypt/wasm/tests/node.mjs
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import assert from 'node:assert/strict';
import * as w from '../../../web/src/crypt/pkg/hearth_crypt_wasm.js';

const here = (p) => fileURLToPath(new URL(p, import.meta.url));
w.initSync({ module: readFileSync(here('../../../web/src/crypt/pkg/hearth_crypt_wasm_bg.wasm')) });
const hex = (s) => Uint8Array.from(s.match(/../g) ?? [], (b) => parseInt(b, 16));
const b64 = (s) => Uint8Array.from(Buffer.from(s, 'base64'));
const vec = (f) => JSON.parse(readFileSync(here(`../../vectors/${f}`), 'utf8')).vectors;
const pattern = (n) => Uint8Array.from({ length: n }, (_, i) => i % 251);
const subtle = globalThis.crypto.subtle;

let n = 0;
for (const v of vec('stream.json')) {
  if (!v.sealedHex) continue;
  const s = hex(v.sealedHex);
  const h = JSON.parse(w.parseHeader(s));
  const header = s.subarray(0, h.headerLen);
  let fileKey = hex(v.fileKey);
  if (v.keyed) {
    // The key block, opened with WebCrypto as the server's Go would.
    const owner = await subtle.importKey('raw', hex(v.keyed.ownerKey), 'AES-GCM', false, ['decrypt']);
    fileKey = new Uint8Array(await subtle.decrypt({ name: 'AES-GCM', iv: header.subarray(40, 52), additionalData: header.subarray(0, 40) }, owner, header.subarray(52, 100)));
    assert.deepEqual(fileKey, hex(v.fileKey));
  }
  const pk = w.payloadKey(fileKey, header);
  assert.equal(Buffer.from(pk).toString('hex'), v.payloadKey);
  const key = await subtle.importKey('raw', pk, 'AES-GCM', false, ['encrypt', 'decrypt']);
  const C = 1 << h.exp, plain = pattern(v.plaintextLen);
  assert.equal(w.plainSize(s.length, h.exp, h.headerLen), v.plaintextLen);
  assert.equal(w.sealedSize(v.plaintextLen, h.exp, h.headerLen), s.length);
  const count = Math.max(1, Math.ceil(v.plaintextLen / C));
  const ws = new w.WasmStream(fileKey, header);
  for (let i = 0; i < count; i++) {
    const last = i === count - 1;
    const ct = s.subarray(h.headerLen + i * (C + 16), Math.min(s.length, h.headerLen + (i + 1) * (C + 16)));
    const pt = plain.subarray(i * C, Math.min(plain.length, (i + 1) * C));
    const iv = w.chunkNonce(i, last);
    const web = new Uint8Array(await subtle.encrypt({ name: 'AES-GCM', iv, additionalData: header }, key, pt));
    assert.deepEqual(web, ct, `${v.name} chunk ${i} (WebCrypto)`);
    assert.deepEqual(ws.sealChunk(i, last, pt), ct, `${v.name} chunk ${i} (wasm)`);
    assert.deepEqual(ws.openChunk(i, last, ct), pt);
    assert.throws(() => ws.openChunk(i, !last, ct));
  }
  ws.free();
  n++;
}
assert.throws(() => w.plainSize(24 + 15, 12, 24));

const m = vec('metadata.json')[0];
const body = JSON.parse(w.metadataOpen(m.envelope, b64(m.signerPublic), m.folder, m.counter));
const fk = w.unwrapKey(hex(m.readerPrivate), b64(body.members[1].key), w.folderContext(m.folder, body.gen));
assert.equal(w.metadataDecrypt(m.envelope, b64(m.signerPublic), m.folder, m.counter, fk), m.entries);
assert.throws(() => w.metadataOpen(m.envelope, b64(m.signerPublic), m.folder, m.counter + 1));
assert.equal(w.metadataSigner(m.envelope), w.fingerprint(b64(m.signerPublic)));

// A fresh account: create, unlock both ways, wrap, seal and read metadata.
let t = performance.now();
const acc = JSON.parse(w.accountCreate('pass phrase'));
const createMs = performance.now() - t;
t = performance.now();
const priv = w.accountUnlock(b64(acc.public), b64(acc.sealedPrivate), b64(acc.passWrap), 'pass phrase');
const unlockMs = performance.now() - t;
assert.deepEqual(w.accountUnlockRecovery(b64(acc.public), b64(acc.sealedPrivate), b64(acc.recoveryWrap), acc.recoveryKey), priv);
assert.throws(() => w.accountUnlock(b64(acc.public), b64(acc.sealedPrivate), b64(acc.passWrap), 'wrong'));
const folderKey = w.randomKey();
const ctx = w.folderContext('9', 1);
const draft = { folder: '9', counter: 1, gen: 1, members: [{ user: 'me', fp: acc.fingerprint, write: true, key: Buffer.from(w.wrapKey(b64(acc.public), folderKey, ctx)).toString('base64') }] };
const env = w.metadataSeal(JSON.stringify(draft), '{"entries":{}}', folderKey, priv);
const b2 = JSON.parse(w.metadataOpen(env, b64(acc.public), '9', 1));
const fk2 = w.unwrapKey(priv, b64(b2.members[0].key), ctx);
assert.equal(w.metadataDecrypt(env, b64(acc.public), '9', 1, fk2), '{"entries":{}}');

// Talk (docs/talk-format.md): Bob's device opens the vector's generation
// and message; a tampered one is refused; then the speed of a page.
const tv = vec('talk.json')[0];
const bobRing = new w.WasmTalk(2);
// Bob's own identity, sealed under an unlock key of his and opened back.
const bobUnlock = w.randomKey();
const bobMade = JSON.parse(bobRing.createIdentity(bobUnlock, 2, 1));
const reopened = new w.WasmTalk(2);
reopened.openIdentity(bobUnlock, b64(bobMade.sealed), b64(bobMade.public), 2, 1);
assert.throws(() => reopened.openIdentity(w.randomKey(), b64(bobMade.sealed), b64(bobMade.public), 2, 1));
// The vector's Alice, from her sealed identity and unlock key (user 1).
const aliceRing = new w.WasmTalk(1);
aliceRing.openIdentity(hex(tv.unlockKey), hex(tv.sealedIdentity), hex(tv.alicePublic), 1, 1);
aliceRing.addRoomKey(10, 1, hex(tv.roomKey));
const tmsg = hex(tv.message);
let opened = JSON.parse(aliceRing.openMany(tmsg, Uint32Array.of(tmsg.length)));
assert.equal(JSON.stringify(opened[0].p), tv.payload);
const tbad = tmsg.slice(); tbad[70] ^= 1;
opened = JSON.parse(aliceRing.openMany(tbad, Uint32Array.of(tbad.length)));
assert.ok(opened[0].e, 'a changed message is refused');
assert.deepEqual(w.talkPrfUnwrap(hex(tv.prfOutput), hex(tv.prfWrap), 1), hex(tv.unlockKey));
assert.deepEqual(w.talkPrfInput(), hex(tv.prfInput));
// A generation made here, wrapped for Bob's new identity, opened by him.
aliceRing.addSigner(2, 1, b64(bobMade.public).subarray(5 + 1216));
bobRing.addSigner(1, 1, hex(tv.alicePublic).subarray(5 + 1216));
const g = JSON.parse(aliceRing.newGeneration(11, 1));
const wrapForBob = aliceRing.wrapFor(b64(bobMade.public), 11, 1);
t = performance.now();
const bobKey = bobRing.openGeneration(wrapForBob, 11, 1, 1, 1, b64(g.commitment), b64(g.signature));
const unwrapMs = performance.now() - t;
assert.deepEqual(bobKey, b64(g.key));
assert.throws(() => bobRing.openGeneration(wrapForBob, 11, 1, 1, 1, b64(g.commitment), new Uint8Array(64)));
// Throughput: 5,000 short messages sealed, then opened in pages of 50.
const enc = new TextEncoder();
const msgs = [];
for (let i = 0; i < 5000; i++) msgs.push(aliceRing.seal(1, 11, 1, 0, globalThis.crypto.getRandomValues(new Uint8Array(16)), enc.encode(`{"v":1,"text":"message number ${i}"}`)));
t = performance.now();
let ok = 0;
for (let i = 0; i < msgs.length; i += 50) {
  const page = msgs.slice(i, i + 50);
  const all = new Uint8Array(page.reduce((a, x) => a + x.length, 0));
  let at = 0; for (const x of page) { all.set(x, at); at += x.length; }
  for (const r of JSON.parse(bobRing.openMany(all, Uint32Array.from(page, (x) => x.length)))) if (r.p) ok++;
}
const openPerSec = Math.round(5000 / ((performance.now() - t) / 1000));
assert.equal(ok, 5000);
console.log(JSON.stringify({ talkOpenPerSecond: openPerSec, talkUnwrapMs: Math.round(unwrapMs * 10) / 10 }));
assert.ok(openPerSec >= 5000, `Talk opens ${openPerSec} messages a second, under the budget of 5,000`);

let linkPasswordMs = 0;
// End-to-end links: the maker's secrets, the visitor's key from the
// fragment (and the password, timed: what a visitor waits for), the
// manifest and the keep round-trip; the wrong password or token fails.
{
  const token = 'AbCdEfGhJkMnPqRsTuVwXy', manifest = '{"v":1,"dir":false,"name":"a","entries":{}}';
  const plain = JSON.parse(w.linkNew(undefined));
  assert.equal(plain.fragment.length, 43);
  assert.equal(plain.salt, null);
  assert.deepEqual(w.linkKey(plain.fragment, undefined, undefined), b64(plain.key));
  const sealed = w.linkSealManifest(b64(plain.key), token, manifest);
  assert.equal(w.linkOpenManifest(w.linkKey(plain.fragment, undefined, undefined), token, sealed), manifest);
  assert.throws(() => w.linkOpenManifest(b64(plain.key), 'AbCdEfGhJkMnPqRsTuVwXz', sealed));
  const proof = new Uint8Array(await subtle.digest('SHA-256', w.linkProof(b64(plain.key))));
  assert.deepEqual(proof, b64(plain.verifier));
  const pw = JSON.parse(w.linkNew('sand and sea'));
  const t0 = performance.now();
  assert.deepEqual(w.linkKey(pw.fragment, 'sand and sea', b64(pw.salt)), b64(pw.key));
  linkPasswordMs = performance.now() - t0;
  assert.notDeepEqual(w.linkKey(pw.fragment, 'sand and see', b64(pw.salt)), b64(pw.key));
  const fk = w.randomKey();
  const keep = w.linkSealKeep(fk, '42', 2, token, pw.fragment, b64(pw.key));
  assert.deepEqual(JSON.parse(w.linkOpenKeep(fk, '42', 2, token, keep)), { fragment: pw.fragment, key: pw.key });
  assert.throws(() => w.linkOpenKeep(fk, '42', 3, token, keep));
}

// Speed, one thread: WebCrypto against WebAssembly AES-GCM on 1 MiB chunks.
const mib = 1 << 20, rounds = 64, chunk = globalThis.crypto.getRandomValues(new Uint8Array(65536));
const big = new Uint8Array(mib); for (let i = 0; i < mib; i += 65536) big.set(chunk, i);
const header = w.streamHeader(20, new Uint8Array(16));
const fkey = w.randomKey();
const wkey = await subtle.importKey('raw', w.payloadKey(fkey, header), 'AES-GCM', false, ['encrypt']);
t = performance.now();
for (let i = 0; i < rounds; i++) await subtle.encrypt({ name: 'AES-GCM', iv: w.chunkNonce(i, false), additionalData: header }, wkey, big);
const webMBs = rounds / ((performance.now() - t) / 1000);
const ws = new w.WasmStream(fkey, header);
t = performance.now();
for (let i = 0; i < 16; i++) ws.sealChunk(i, false, big);
const wasmMBs = 16 / ((performance.now() - t) / 1000);
console.log(JSON.stringify({ streamVectors: n, accountCreateMs: Math.round(createMs), unlockMs: Math.round(unlockMs), linkPasswordMs: Math.round(linkPasswordMs), webCryptoMiBps: Math.round(webMBs), wasmMiBps: Math.round(wasmMBs) }));
console.log('wasm node tests: ok');
