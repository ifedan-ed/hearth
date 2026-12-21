// A question's pictures use the lightbox. For other attachments resolve
// the original Files ID, not the conversation's attachment ID.
import { Icon } from '../../ui/icons'
import { useLinkedFile } from '../files/useLinkedFile'
import { capi, type ChatAttachment } from './capi'

export default function Attached({ files }: { files: ChatAttachment[] }) {
  const linked = useLinkedFile()
  return (
    <ul className="cp-attached" aria-label="Attachments">
      {linked.viewer}
      {files.map((f) => (
        <li key={f.id} className={`cp-file cp-file-${f.kind}`} title={f.name}>
          {f.kind === 'picture'
            ? <a href="" onClick={(e) => { e.preventDefault(); import('./views/Lightbox').then((m) => m.showAttached(f)) }}>
                <img src={capi.preview(f.id, 256)} alt={f.name} loading="lazy" decoding="async" width={88} height={88} />
              </a>
            : <><Icon name="file" size={18} /><button type="button" className="cp-file-name" onClick={() => linked.open(f.file)}>{f.name}</button></>}
        </li>
      ))}
    </ul>
  )
}
