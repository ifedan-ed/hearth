// A passkey sign-in that can be cancelled. The browser allows one prompt
// at a time, and passkey autofill is a prompt that waits (in the username
// field's suggestions) until the person picks a passkey or the page
// cancels it; lib/webauthn's get has no way to cancel, so the designs'
// identifier-first flows use this one.
import { api, type Boot } from '../../api/client'
import { keepPrf, prfExtension } from '../../lib/prf'
import { b64u } from '../../lib/webauthn'

// autofillAvailable: the browser can offer passkeys in a field's
// suggestions (autocomplete="username webauthn").
export async function autofillAvailable(): Promise<boolean> {
  const pkc = window.PublicKeyCredential as (typeof PublicKeyCredential & { isConditionalMediationAvailable?: () => Promise<boolean> }) | undefined
  return !!(await pkc?.isConditionalMediationAvailable?.().catch(() => false))
}

// Unavailable: the server gave no challenge (it is busy, or refuses), so
// there was nothing to offer. The waiting autofill prompt says nothing
// about it; a pressed button does.
export class Unavailable extends Error {}

// signIn runs one ceremony: the server's challenge, the browser's prompt
// (a dialog, or with autofill the field's suggestions), the server's check.
export async function signIn(opts: { autofill?: boolean; signal?: AbortSignal } = {}): Promise<Boot> {
  const begin = await api<{ id: string; options: any }>('POST', '/auth/passkey/begin').catch((err) => {
    if (opts.autofill) throw new Unavailable()
    throw err
  })
  const pk = begin.options.publicKey
  const cred = (await navigator.credentials.get({
    mediation: opts.autofill ? 'conditional' : undefined,
    signal: opts.signal,
    publicKey: { ...pk, challenge: b64u.decode(pk.challenge), allowCredentials: (pk.allowCredentials ?? []).map((c: any) => ({ ...c, id: b64u.decode(c.id) })), extensions: { ...pk.extensions, ...prfExtension() } },
  })) as PublicKeyCredential
  const r = cred.response as AuthenticatorAssertionResponse
  const answer = {
    id: cred.id, rawId: b64u.encode(cred.rawId), type: cred.type,
    response: {
      clientDataJSON: b64u.encode(r.clientDataJSON), authenticatorData: b64u.encode(r.authenticatorData),
      signature: b64u.encode(r.signature), userHandle: r.userHandle ? b64u.encode(r.userHandle) : null,
    },
    // Talk's PRF secret stays in the page (lib/prf), never sent.
    clientExtensionResults: keepPrf(b64u.encode(cred.rawId), cred.getClientExtensionResults() as Record<string, unknown>),
  }
  return api<Boot>('POST', `/auth/passkey/finish?id=${encodeURIComponent(begin.id)}`, undefined, { raw: JSON.stringify(answer) })
}
