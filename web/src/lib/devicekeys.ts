// forgetDeviceKeys deletes the keys this browser kept for the person
// (Talk's keystore, IndexedDB "hearth-talk"): on sign-out, when the session
// ends elsewhere, and on the signed-out page (a session revoked while no
// tab was open). Kept tiny and free of imports, as it runs on every
// sign-out from the first page.
export function forgetDeviceKeys() {
  try {
    indexedDB.deleteDatabase('hearth-talk')
  } catch {
    // No IndexedDB (a private window that refuses it): nothing was kept.
  }
}
