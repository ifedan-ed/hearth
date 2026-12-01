// A whiteboard put into the chat, opened in Hearth's sketch editor
// (Notes' Excalidraw) by the person whose file it is; its own chunk, and
// Excalidraw only loads with it.
import SketchLoader from '../../notes/SketchLoader'

export default function SketchOpen({ path, onClose }: { path: string; title: string; onClose: () => void }) {
  return <SketchLoader path={path} onClose={onClose} />
}
