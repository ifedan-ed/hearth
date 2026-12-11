// Whether a call's media stopped arriving, said on screen as Reconnecting
// (docs/decisions.md, "Talk's calls: what is still weak"). LiveKit's own
// Reconnecting comes from its signalling, which a cut stops too: a cut
// shorter than about 13 s showed a frozen picture and no word. The page
// looks at what it receives instead: live.ts samples the bytes that came
// in (the others' sound and pictures, and the server's reports on what
// this tab sends) every POLL_MS, and when the count stands still for
// STALL_MS while something was expected, the call says Reconnecting
// until it moves again. Its own module so the timing is tested without
// LiveKit's client.

export const STALL_MS = 2_500
export const POLL_MS = 500

export class StallWatch {
  private bytes = -1
  private since = 0

  // sample takes the bytes received so far at `now`, undefined while
  // nothing is expected (alone in the call, everyone muted with no
  // camera), and says whether the media stands still.
  sample(bytes: number | undefined, now: number): boolean {
    if (bytes === undefined) {
      this.bytes = -1
      return false
    }
    // Any change counts as media arriving: more bytes, or fewer when a
    // track left the count (someone gone, a camera off).
    if (bytes !== this.bytes) {
      this.bytes = bytes
      this.since = now
      return false
    }
    return now - this.since >= STALL_MS
  }
}
