import { useEffect, useState } from 'react'
import { api, type Schemas } from '../api/client'

// useServerOf gives address back once its server says that it takes shares
// (GET /shares/recipients/server), '' until then and when it does not. It
// is asked half a second after the last change, so that no half-typed
// domain is; the server remembers the answers. address: name@server typed
// in full, or ''.
export function useServerOf(address: string): string {
  const [there, setThere] = useState('')
  useEffect(() => {
    if (!address) return
    let live = true
    const t = setTimeout(() => {
      void api<Schemas['ServerThereOutputBody']>('GET', `/shares/recipients/server?address=${encodeURIComponent(address)}`)
        .then((r) => { if (live && r.there) setThere(address) }, () => {})
    }, 500)
    return () => {
      live = false
      clearTimeout(t)
    }
  }, [address])
  return there === address ? there : ''
}
