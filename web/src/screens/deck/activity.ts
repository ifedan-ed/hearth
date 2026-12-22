// How a history entry reads (internal/deck records the action and the
// words it needs; the server writes no sentences).
import type { Activity } from './dapi'

const s = (v: unknown) => (typeof v === 'string' ? v : '')

export function activityText(a: Activity): string {
  const d = a.details ?? {}
  switch (a.action) {
    case 'board_created': return 'made the board'
    case 'board_renamed': return `renamed the board from ${s(d.from)} to ${s(d.title)}`
    case 'board_archived': return 'archived the board'
    case 'board_unarchived': return 'unarchived the board'
    case 'board_deleted': return 'deleted the board'
    case 'board_restored': return 'restored the board'
    case 'board_imported': return 'imported the board'
    case 'board_duplicated': return `made the board as a copy of ${s(d.title)}`
    case 'board_shared': return `shared the board with ${s(d.with)}`
    case 'board_unshared': return `stopped sharing the board with ${s(d.with)}`
    case 'stack_created': return `added the stack ${s(d.title)}`
    case 'stack_deleted': return `deleted the stack ${s(d.title)}`
    case 'stack_restored': return `restored the stack ${s(d.title)}`
    case 'stack_cards_archived': return `archived the cards of ${s(d.title)}`
    case 'card_created': return `added the card ${s(d.title)} to ${s(d.stack)}`
    case 'card_renamed': return `renamed the card from ${s(d.from)} to ${s(d.title)}`
    case 'card_described': return 'changed the description'
    case 'card_due_set': return `set the due date to ${d.due ? new Date(s(d.due)).toLocaleString() : ''}`
    case 'card_due_cleared': return 'removed the due date'
    case 'card_start_set': return `set the start date to ${d.start ? new Date(s(d.start)).toLocaleString() : ''}`
    case 'card_start_cleared': return 'removed the start date'
    case 'card_linked': return d.title ? `linked the card ${s(d.title)}` : 'linked a card on another board'
    case 'card_unlinked': return d.title ? `unlinked the card ${s(d.title)}` : 'unlinked a card on another board'
    case 'card_done': return 'marked the card as done'
    case 'card_undone': return 'marked the card as not done'
    case 'card_archived': return 'archived the card'
    case 'card_unarchived': return 'unarchived the card'
    case 'card_moved': return d.board ? `moved the card to ${s(d.to)} on ${s(d.board)}` : `moved the card from ${s(d.from)} to ${s(d.to)}`
    case 'card_deleted': return `deleted the card ${s(d.title)}`
    case 'card_restored': return `restored the card ${s(d.title)}`
    case 'card_assigned': return `assigned ${s(d.to)}`
    case 'card_unassigned': return `unassigned ${s(d.from)}`
    case 'label_added': return `added the label ${s(d.label)}`
    case 'label_removed': return `removed the label ${s(d.label)}`
    case 'comment_added': return `commented: ${s(d.comment)}`
    case 'attachment_added': return `attached ${s(d.name)}`
    case 'attachment_removed': return `removed the attachment ${s(d.name)}`
  }
  return a.action.replace(/_/g, ' ')
}
