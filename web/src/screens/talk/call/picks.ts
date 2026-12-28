// What a person last chose for a call in this browser: the microphone,
// camera and speaker and what stands behind them (background/choice.ts),
// for every call, and whether a meeting starts with the microphone and the
// camera on (screens/meet/capture.ts, Devices.tsx). Kept in
// localStorage: a device's id means something only in the browser that
// gave it. A module of its own, without LiveKit, so a meeting's page can
// read it before the call is loaded.

const KEY = 'hearth.callDevices'

export type Picks = { mic?: boolean; camera?: boolean; background?: string } & Partial<Record<MediaDeviceKind, string>>

export function picks(): Picks {
  try {
    const p: unknown = JSON.parse(localStorage.getItem(KEY) ?? '{}')
    return p && typeof p === 'object' ? p : {}
  } catch {
    // Storage refused, or not ours: nothing chosen yet.
    return {}
  }
}

export function keep(change: Picks) {
  try {
    localStorage.setItem(KEY, JSON.stringify({ ...picks(), ...change }))
  } catch {
    // A private mode may refuse storage: the choice then lasts as long
    // as the page.
  }
}
