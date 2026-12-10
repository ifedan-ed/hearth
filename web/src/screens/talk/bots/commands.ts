// Slash commands in a Standard chat (internal/talkbots commands.go). A
// message that starts with a command is sent to the command route, never
// into the chat, so the command's words do not stay there; what it makes
// (a poll, a reminder later) the server writes. The answer is for the
// sender alone: a short note, or why it was refused. Encrypted chats
// have no commands (the server cannot read them), so nothing here runs
// there. Sending one is run.ts, fetched with the first command.

// The commands offered in the smart picker ("/" in the composer), each
// put into the field to finish.
export const COMMANDS = [
  { id: 'poll', name: 'Poll', start: '/poll ' },
  { id: 'remind', name: 'Reminder', start: '/remind me in ' },
] as const

// isCommand says whether a message is a command: "/word" at its start
// ("/xkcd" is the picker's, not the server's).
export function isCommand(text: string): boolean {
  const m = /^\s*\/([a-z]+)(\s|$)/i.exec(text)
  return !!m && m[1].toLowerCase() !== 'xkcd'
}

// fill puts a command's start into the composer and its caret at the end.
export function fill(field: HTMLTextAreaElement | null, text: string) {
  if (!field) return
  field.value = text
  field.dispatchEvent(new Event('input', { bubbles: true }))
  field.focus()
  field.setSelectionRange(text.length, text.length)
}
