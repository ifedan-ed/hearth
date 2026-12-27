// A call carried by another server's LiveKit (docs/talk-servers.md,
// "Calls"): the page may reach only the addresses its policy names, which
// are those the server knew for this person as it made the page.
import type { Boot } from '../../../api/client'
import { remember, type Resume } from './resume'

// reach has the page able to go into a call at url. Where its policy does
// not name the address yet, the page loads again, once, and comes back
// into the call r; again: that has been done.
export async function reach(url: string, r: Resume, again: boolean) {
  // As the page came: what the server said since is not in its policy.
  const boot = JSON.parse(document.getElementById('boot')?.textContent || '{}') as Partial<Boot>
  if (boot.callServers?.includes(url)) return
  if (!again) {
    remember(r)
    location.reload()
    // Still here: the person chose to stay, for what they had not saved.
    await new Promise((ok) => setTimeout(ok, 10_000))
    remember(null)
  }
  throw new Error('The call could not start')
}
