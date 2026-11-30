// The preview's hook, shared by the document's own screen (TypstFile)
// and a public share's read-only view (ReadOnly).
import { useEffect, useMemo, useState } from 'react'
import type { FileSource } from './access'
import { Previewer, type Compiled } from './preview'

// useTypstPreview keeps one previewer for a document and what it last
// compiled; the caller tells the previewer what text to compile.
export function useTypstPreview(main: string, source: FileSource) {
  const [compiled, setCompiled] = useState<Compiled>({ pages: [], diagnostics: [], ms: 0, version: 0 })
  const previewer = useMemo(() => new Previewer(main, source, setCompiled),
    // A new previewer for a new file or folder only.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [main, source.prefix, source.folder, source.fonts?.join('\n')])
  useEffect(() => () => previewer.close(), [previewer])
  return { previewer, compiled }
}
