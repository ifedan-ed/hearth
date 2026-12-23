// The text and Markdown editors use the same file actions. On a
// narrow screen the tools move below the name and the primary action.
import type { ReactNode } from 'react'
import { EditorBar } from '../../ui/editorbar'
import { Icon } from '../../ui/icons'
import { Button, IconButton } from '../../ui/ui'
import { focusViewerClose } from './viewerFocus'
import type { TextFile } from './textfile'
import './textEditor.css'

export function TextEditorBar({ name, f, onClose, edit, details, labelActions, children }: {
  name: string; f: TextFile; onClose: () => void; edit?: () => void; details?: () => void; labelActions?: boolean; children: ReactNode
}) {
  const state = f.saving ? 'Saving…' : f.dirty ? 'Unsaved changes' : 'Saved'
  return (
    <div className="writing-bar" data-surface="toolbar">
      <EditorBar
        lead={<IconButton icon="x" label="Close" ref={focusViewerClose} onClick={() => void f.leave(onClose)} />}
        title={<>
          <Icon name="doc" size={24} />
          <span className="writing-name" title={name}>{name}</span>
          {f.editing && <span className="writing-state" role="status">{state}</span>}
        </>}>
        <div className={`writing-tools${labelActions ? ' labeled' : ''}`}>
          {children}
          <div className="writing-file-actions">
            {details && (labelActions
              ? <Button kind="ghost" icon="info" onClick={() => void f.leave(details)}>Details</Button>
              : <IconButton icon="info" label="Details" onClick={() => void f.leave(details)} />)}
            {labelActions
              ? <Button kind="ghost" icon="download" disabled={!f.download} onClick={f.download}>Download</Button>
              : <IconButton icon="download" label="Download" disabled={!f.download} onClick={f.download} />}
          </div>
        </div>
        {f.editing ? (
          <>
            <Button icon="read" kind="ghost" onClick={() => void f.leave(() => f.setEditing(false))}>Read</Button>
            <Button kind="primary" icon="save" busy={f.saving} disabled={!f.dirty} onClick={() => void f.save()}>Save</Button>
          </>
        ) : edit && <Button kind="primary" icon="pencil" onClick={edit}>Edit</Button>}
      </EditorBar>
    </div>
  )
}
