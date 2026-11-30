// The secret a passkey's PRF extension gives at sign-in (WebAuthn's prf,
// docs/talk-format.md "Unlock wraps"): asked for in the same touch that
// signs the person in, never sent to the server, and held here only until
// Talk takes it to open the person's messages on this device. Lives in the
// page's memory alone: a reload forgets it.

// PRF_INPUT is the one value Talk's passkeys are evaluated with:
// SHA-256("hearth talk unlock v1"), the core's talk::prf_input (held equal
// by prf.node.test.ts against crypt/vectors/talk.json).
export const PRF_INPUT_HEX = '06be5482e92186f28bef55ccef3ce008de16acaee4af7a26e60b3d00b0227250'

export function prfInput(): Uint8Array {
  return Uint8Array.from(PRF_INPUT_HEX.match(/../g)!, (h) => parseInt(h, 16))
}

// The extension to add to a sign-in's request.
export function prfExtension() {
  return { prf: { eval: { first: prfInput() } } }
}

type Held = { credentialId: string; output: Uint8Array }
let held: Held | null = null

// keepPrf takes the PRF result out of a credential's extension results
// (so it is never posted to the server) and holds it. A passkey that gave
// none leaves nothing: it is a passkey without PRF, whatever the browser
// claimed.
export function keepPrf(credentialId: string, results: Record<string, unknown>): Record<string, unknown> {
  const prf = results.prf as { results?: { first?: ArrayBuffer | Uint8Array } } | undefined
  const { prf: _drop, ...rest } = results
  void _drop
  const first = prf?.results?.first
  const out = first ? new Uint8Array(first instanceof ArrayBuffer ? first : first.buffer.slice(first.byteOffset, first.byteOffset + first.byteLength)) : null
  held = out && out.length === 32 ? { credentialId, output: out } : null
  return rest
}

// takePrf gives the held secret once and forgets it.
export function takePrf(): Held | null {
  const h = held
  held = null
  return h
}
