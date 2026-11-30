// EditorBar is the bar on top of an editor or a thing's page that has an
// address of its own (a contact, a task's panel): the way out on the left
// (Close, Back), the title, the actions on the right (Save, Edit, More).
// It stays on top while the page scrolls, as Outlook's and Google
// Calendar's do on a phone. An editor in a dialog uses Dialog's `page`
// instead, which draws the same bar on a phone (docs/design-system.md,
// "Dialogs and sheets"). Its styles come with it (editorbar.css), so they
// load with the screens that use it.
import type { ReactNode } from 'react'
import './editorbar.css'

export function EditorBar({ lead, title, children }: {
  // lead: the way out (an IconButton: Close or Back), or nothing.
  lead?: ReactNode
  // title: the page's heading; without one the actions keep to the right.
  title?: ReactNode
  // children: the actions, primary last.
  children?: ReactNode
}) {
  return (
    <div className="editor-bar">
      {lead}
      {title ? <h1>{title}</h1> : <span className="editor-bar-gap" />}
      {children}
    </div>
  )
}
