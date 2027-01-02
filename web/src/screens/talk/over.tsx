// What an open chat opens over itself: the + menu, the smart picker, send
// later and the scheduled messages, the GIFs and the emoji, the details,
// and a card's file. Its own chunk, fetched once a chat is open
// (Talk.tsx, RoomPane, which holds what is open); what each opens is a
// chunk of its own in turn.
import { lazy, Suspense, useCallback, type ComponentType, type Dispatch, type RefObject, type SetStateAction } from 'react'
import type { Opening } from './opening'
import type { Reaction, Room } from './store'
import type { Media, Picking, Quote } from './Talk'

function named<M, P>(load: () => Promise<M>, pick: (m: M) => ComponentType<P>) {
  return lazy(async () => ({ default: pick(await load()) }))
}
const PlusMenu = named(() => import('./plus'), (m) => m.PlusMenu)
const SmartPicker = lazy(() => import('./picker'))
const loadLater = () => import('./later-ui')
const SendLater = named(loadLater, (m) => m.SendLater)
const ScheduledPanel = named(loadLater, (m) => m.ScheduledPanel)
const MediaPicker = lazy(() => import('./media/Picker'))
const EmojiHost = lazy(() => import('./reacting'))
const Details = named(() => import('./panels'), (m) => m.Details)
// A card's file or a file made in the chat, opened over the chat.
const Opened = lazy(() => import('./opening'))

type Set<T> = Dispatch<SetStateAction<T>>

export default function Over({ room, me, copilot, composer, gifs, reacts, setMaking, plus, setPlus, picker, setPicker, later, setLater,
  scheduled, setScheduled, media, setMedia, picking, setPicking, details, setDetails, opened, setOpened, quote, setQuote }: {
  room: Room; me: number; copilot: boolean; composer: RefObject<HTMLTextAreaElement | null>; gifs: () => void; reacts: Map<number, Reaction[]>
  setMaking: Set<boolean>
  plus: DOMRect | null; setPlus: Set<DOMRect | null>
  picker: boolean | 'image'; setPicker: Set<boolean | 'image'>
  later: { anchor: DOMRect; text: string } | null; setLater: Set<{ anchor: DOMRect; text: string } | null>
  scheduled: boolean; setScheduled: Set<boolean>
  media: Media | null; setMedia: Set<Media | null>
  picking: Picking | null; setPicking: Set<Picking | null>
  details: boolean; setDetails: Set<boolean>
  opened: Opening | null; setOpened: Set<Opening | null>
  quote: Quote | null; setQuote: Set<Quote | null>
}) {
  const closeOpened = useCallback(() => setOpened(null), [setOpened])
  return (
    <>
      {plus && <Suspense fallback={null}><PlusMenu anchor={plus} room={room} onClose={() => setPlus(null)} onOpen={setOpened} onThread={() => setMaking(true)} onGifs={gifs} /></Suspense>}
      {picker && <Suspense fallback={null}><SmartPicker room={room} start={picker === 'image' ? 'image' : undefined} onClose={() => setPicker(false)} onGifs={gifs}
        commandField={room.standard ? composer : undefined} /></Suspense>}
      {later && <Suspense fallback={null}><SendLater {...later} room={room} onClose={() => setLater(null)} field={composer} quote={quote} onQuoteDone={() => setQuote(null)} onList={() => setScheduled(true)} /></Suspense>}
      {scheduled && <Suspense fallback={null}><ScheduledPanel room={room} onClose={() => setScheduled(false)} /></Suspense>}
      {media && <Suspense fallback={null}><MediaPicker room={room.id} far={room.far} {...media} onClose={() => setMedia(null)} /></Suspense>}
      {picking && <Suspense fallback={null}><EmojiHost {...picking} room={room.id} me={me} reacts={picking.seq ? reacts.get(picking.seq) : undefined}
        composer={composer} onClose={() => setPicking(null)} /></Suspense>}
      {details && <Suspense fallback={null}><Details room={room} me={me} copilot={copilot} onClose={() => setDetails(false)} /></Suspense>}
      {opened && <Suspense fallback={null}><Opened what={opened} onClose={closeOpened} /></Suspense>}
    </>
  )
}
