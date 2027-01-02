// This browser's first opening of Talk for a person, or its first since a
// new sign-in: the keys made, or opened from what the server keeps sealed.
// Its own chunk: a browser that holds the keys already needs none of it.
import type { Schemas } from '../../api/client'
import { takePrf } from '../../lib/prf'
import { call, csrf } from './crypt'

export async function enrol(user: number, me: Schemas['TalkList']['me']) {
  if (!me.ready) {
    await call('setup', { user, csrf: csrf(), sealedCopy: me.newKeysSealedCopy, tag: me.tag })
    return
  }
  // A new device, or a new sign-in in this browser: one request opens
  // everything, nothing asked. A passkey that gave its PRF secret at this
  // sign-in opens it by itself; otherwise Hearth's sealed copy, after which
  // the passkey gets its own wrap.
  const prf = takePrf()
  const viaPasskey = prf ? await call('unlockPrf', { user, credentialId: prf.credentialId, output: prf.output.slice() }) : { ok: false }
  if (!viaPasskey.ok) {
    await call('unlock', { user, csrf: csrf() })
    if (prf) await call('addPrfWrap', { credentialId: prf.credentialId, output: prf.output, csrf: csrf() }).catch(() => {})
  }
  prf?.output.fill(0)
}
