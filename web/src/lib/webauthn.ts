// Passkeys in the browser: the server's options arrive as JSON with
// base64url strings where the WebAuthn API wants bytes, and the answer goes
// back the same way. Written out (a few lines) rather than a library.
const b64u = {
  decode(s: string): ArrayBuffer {
    const b = atob(s.replace(/-/g, '+').replace(/_/g, '/') + '==='.slice((s.length + 3) % 4))
    const out = new Uint8Array(b.length)
    for (let i = 0; i < b.length; i++) out[i] = b.charCodeAt(i)
    return out.buffer
  },
  encode(buf: ArrayBuffer): string {
    let s = ''
    for (const c of new Uint8Array(buf)) s += String.fromCharCode(c)
    return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
  },
}
export { b64u }

import { keepPrf, prfExtension } from './prf'

type Json = Record<string, any>

export function supported(): boolean {
  return typeof window.PublicKeyCredential === 'function'
}

// create registers a new passkey from the server's creation options.
export async function create(options: Json): Promise<Json> {
  const pk = options.publicKey
  const cred = (await navigator.credentials.create({
    publicKey: {
      ...pk,
      challenge: b64u.decode(pk.challenge),
      user: { ...pk.user, id: b64u.decode(pk.user.id) },
      excludeCredentials: (pk.excludeCredentials ?? []).map((c: Json) => ({ ...c, id: b64u.decode(c.id) })),
    },
  })) as PublicKeyCredential
  const r = cred.response as AuthenticatorAttestationResponse
  return {
    id: cred.id,
    rawId: b64u.encode(cred.rawId),
    type: cred.type,
    response: {
      clientDataJSON: b64u.encode(r.clientDataJSON),
      attestationObject: b64u.encode(r.attestationObject),
      transports: r.getTransports?.() ?? [],
    },
    clientExtensionResults: cred.getClientExtensionResults(),
  }
}

// get answers a sign-in prompt from the server's request options. It also
// asks the passkey for Talk's PRF secret (lib/prf), kept in the page and
// left out of what goes to the server.
export async function get(options: Json): Promise<Json> {
  const pk = options.publicKey
  const cred = (await navigator.credentials.get({
    mediation: options.mediation || undefined,
    publicKey: {
      ...pk,
      challenge: b64u.decode(pk.challenge),
      allowCredentials: (pk.allowCredentials ?? []).map((c: Json) => ({ ...c, id: b64u.decode(c.id) })),
      extensions: { ...pk.extensions, ...prfExtension() },
    },
  })) as PublicKeyCredential
  const r = cred.response as AuthenticatorAssertionResponse
  return {
    id: cred.id,
    rawId: b64u.encode(cred.rawId),
    type: cred.type,
    response: {
      clientDataJSON: b64u.encode(r.clientDataJSON),
      authenticatorData: b64u.encode(r.authenticatorData),
      signature: b64u.encode(r.signature),
      userHandle: r.userHandle ? b64u.encode(r.userHandle) : null,
    },
    clientExtensionResults: keepPrf(b64u.encode(cred.rawId), cred.getClientExtensionResults() as Record<string, unknown>),
  }
}
