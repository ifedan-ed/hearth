// Hands the key page's answer (the address's fragment, as it came) to the
// Passwords settings dialog in the tab that opened the key page, then
// closes this tab. The dialog reads and checks it
// (web/src/screens/passwords/securityKey.ts, readAnswer); this page only
// carries it, so it needs none of the app. Both ways are same-origin: a
// BroadcastChannel for a tab that is awake, a stored copy for one a phone
// suspended (taken out when read). The name is securityKey.ts's KEY.
'use strict'
;(() => {
  const KEY = 'hearth-passwords-key'
  const raw = location.hash.slice(1)
  // Out of the address bar and the tab's history.
  history.replaceState(null, '', location.pathname)
  if (raw) {
    try {
      localStorage.setItem(KEY, raw)
    } catch {
      // no storage (a private mode): the channel alone
    }
    try {
      const channel = new BroadcastChannel(KEY)
      channel.postMessage(raw)
      channel.close()
    } catch {
      // no channel: the stored copy alone
    }
  }
  window.close()
  // Still open (the browser keeps tabs it did not open by script).
  document.getElementById('done').hidden = false
})()
