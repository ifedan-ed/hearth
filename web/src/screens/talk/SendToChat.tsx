// Send to a chat, on files in Files (their row's menu, a selection, the
// details' Sharing, the viewer): the chat is chosen, each file is shared
// with its members (Can view, an ordinary Hearth share) and shown in it as
// a card, exactly as Share from Files in the chat's + menu does
// (attach.ts). Its own chunk; Talk opens in this tab when it is used.
import { useState } from 'react'
import type { SelectionDialogProps } from '../../shell/modules'
import { shareIntoChat } from './attach'
import { ChatSend } from './sendto'

export default function SendToChat({ items, onDone, onClose }: SelectionDialogProps) {
  // left: the files not sent yet, so that trying again after one failed
  // sends none twice.
  const [left, setLeft] = useState(items)
  return (
    <ChatSend title="Send to a chat" onClose={onClose} send={async (r) => {
      for (const [i, it] of left.entries()) {
        await shareIntoChat(r.id, it)
        setLeft(left.slice(i + 1))
      }
      onDone()
    }}>
      <p className="muted">Everyone in the chat can view {items.length === 1 ? items[0].name : `these ${items.length} files`}</p>
    </ChatSend>
  )
}
