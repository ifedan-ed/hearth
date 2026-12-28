// How long each person in the call has spoken, from LiveKit's word on who is
// speaking now: kept in this tab only, for as long as the call.
export class Spoke {
  private since = new Map<string, number>()
  private total = new Map<string, number>()

  /** now: those speaking from this moment on, and nobody else. */
  now(who: string[], at: number) {
    for (const [id, from] of this.since) {
      if (who.includes(id)) continue
      this.total.set(id, (this.total.get(id) ?? 0) + at - from)
      this.since.delete(id)
    }
    for (const id of who) if (!this.since.has(id)) this.since.set(id, at)
  }

  /** of is how many ms who has spoken by now. */
  of(who: string, at: number) {
    const from = this.since.get(who)
    return (this.total.get(who) ?? 0) + (from === undefined ? 0 : at - from)
  }
}
