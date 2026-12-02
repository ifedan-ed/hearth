// The open chat's way of opening what a card points to (opening.tsx),
// handed down to the cards in its messages, its threads and its details.
// The opened file is drawn by the chat itself, over the window, never
// inside the message: a message row is a container for layout (its
// content-visibility) and moves with a finger (swiping to reply), and an
// editor drawn inside it was caught in both (docs/decisions.md, "Talk:
// files made in a chat open over it"). Only the context is here, so the
// chunks that draw cards gain nothing.
import { createContext, useContext } from 'react'
import type { Card } from './media/types'

export const OpenCard = createContext<((c: Card) => void) | null>(null)

// useOpenCard is the chat's opener, or null outside a chat.
export const useOpenCard = () => useContext(OpenCard)
