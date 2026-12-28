// A call is several LiveKit rooms one after another: a new one after a lost
// connection, and one for each breakout room. eachRoom listens in whichever
// this tab is in, until the call is over.
import type { Room } from 'livekit-client'
import * as live from './live'

/** eachRoom calls enter in the room this tab is in and in each after it;
 *  what enter gives is called as that room is left. over: the call ended. */
export function eachRoom(enter: (room: Room) => () => void, over: () => void) {
  const call = live.getLive()?.call?.id
  let room: Room | null = null
  let leave = () => {}
  const look = () => {
    const ended = live.getLive()?.call?.id !== call
    const now = ended ? null : live.lkRoom()
    if (now !== room) {
      leave()
      room = now
      leave = now ? enter(now) : () => {}
    }
    if (!ended) return
    stop()
    over()
  }
  const stop = live.subscribe(look)
  look()
}
