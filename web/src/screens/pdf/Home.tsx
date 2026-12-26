// The PDF app (/pdf): its frame and navigation (New PDF, the PDFs one
// worked on lately, the tools that start without a document, then what
// other modules add: Signing), around the recent PDFs or a guest's view.
// ?tool=open, merge, convert or new opens that tool's dialog.
import { useCallback, useEffect, useRef, useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { currentBoot } from '../../lib/boot'
import { useData } from '../../lib/data'
import { useFileDrop } from '../../lib/filedrop'
import { ago } from '../../lib/format'
import { useKept } from '../../lib/kept'
import { Link, navigate, useSearch } from '../../lib/router'
import { HostedNav } from '../../shell/HostedNav'
import type { ScreenProps } from '../../shell/modules'
import { useRegistry } from '../../shell/registry'
import { DropOverlay } from '../../ui/dropzone'
import { AppFrame, AppNavigation, NavItem } from '../../ui/layout'
import { Button, Empty, ErrorText, Loading, Page, toast, useAction } from '../../ui/ui'
import { FileTile } from '../files/FileIcon'
import { FileRow, useFileMenu } from '../files/filemenu'
import { folderWords } from '../files/paths'
import { PickFiles } from '../files/pick'
import { PickFolder } from '../files/PickFolder'
import { PickSearchField } from '../files/PickSearch'
import { fromInput, useUploader } from '../files/uploads'
import { folderOf, isPdf, pdfApi } from './api'
import { ConvertDialog, MergeDialog, NewPdf } from './Dialogs'
import { isPdfItem } from './Pick'

type Tool = 'new' | 'open' | 'merge' | 'convert' | ''

export default function Home(props: ScreenProps) {
  const { boot, path } = props
  const registry = useRegistry()
  const nav = registry.modules.find((m) => m.id === 'pdf')?.nav ?? []
  // A view another module shows inside PDF (Signing).
  const hosted = registry.hostedFor('pdf', path, boot)
  // The tool in the address (?tool=merge): the navigation's entries
  // link here.
  const tool = (hosted ? '' : new URLSearchParams(useSearch()).get('tool') ?? '') as Tool
  const converts = !!boot.pdf?.convert
  const navigation = (
    <AppNavigation label="PDF" top={<Button kind="primary" icon="plus" className="nav-new" onClick={() => navigate('/pdf?tool=new')}>New PDF</Button>}>
      {nav.filter((e) => e.id !== 'convert' || converts).map((e) => (
        <NavItem key={e.id} name={e.title} icon={e.icon} href={e.href} active={!hosted && e.id === (tool === 'merge' || tool === 'convert' ? tool : 'recent')} />
      ))}
      <HostedNav host="pdf" path={path} boot={boot} />
    </AppNavigation>
  )
  return <AppFrame navigation={navigation}>{hosted ? <hosted.view {...props} /> : <Recent tool={tool} />}</AppFrame>
}

const pdfHref = (id: number) => `/pdf/${id}`

// PAUSE is how long typing must stop before the PDFs are searched.
const PAUSE = 250

// Recent is the PDF home's own view: the PDFs worked on lately as cards, a
// page of them at a time, searched by name on the server, with the open
// tool's dialog over it. PDFs dropped on it or chosen from the device go to
// the person's upload folder.
function Recent({ tool }: { tool: Tool }) {
  const [q, setQ] = useKept('q', '')
  const [page, setPage] = useKept('page', 1)
  const [words, setWords] = useState(q)
  useEffect(() => {
    const t = setTimeout(() => setWords(q), PAUSE)
    return () => clearTimeout(t)
  }, [q])
  const search = (to: string) => { setQ(to); setPage(1) }
  const { data, error, reload } = useData(() => pdfApi.recent(words.trim(), page), [words, page], words || page > 1 ? '' : 'pdfs')
  // Until another page or search has answered, the last one stays.
  const last = useRef(data)
  if (data) last.current = data
  const shown = last.current
  const [folder, setFolder] = useState('')
  const open = (id: number) => navigate(pdfHref(id))
  // Files' own menu on each.
  const menu = useFileMenu(() => void reload(), (it) => open(it.id))
  const files = shown && menu.fix(shown.files)
  const close = () => { setFolder(''); navigate('/pdf', true) }
  const uploader = useUploader(useCallback(() => void reload(), [reload]))
  const input = useRef<HTMLInputElement>(null)
  const upload = useAction(async (list: File[]) => {
    const pdfs = list.filter((f) => isPdf(f.name, f.type))
    if (!pdfs.length) return toast('Only PDFs can be added here')
    const to = await api<Schemas['UploadFolder']>('GET', '/me/upload-folder')
    await uploader.send(fromInput(pdfs), to.gone ? '/' : to.path)
  })
  const zone = useFileDrop((dt) => void upload.run(Array.from(dt.files)), !tool)
  return (
    <div className="pdf-home" {...zone.area}>
      <Page title="Recent PDFs" action={<>
        {/* On a phone the navigation (and its New PDF) is folded away, so
            the page's head offers it too. */}
        <span className="only-phone"><Button kind="primary" icon="plus" onClick={() => navigate('/pdf?tool=new')}>New PDF</Button></span>
        <Button icon="folder" onClick={() => navigate('/pdf?tool=open')}>Open a PDF</Button>
        <Button icon="upload" busy={upload.busy} onClick={() => input.current?.click()}>Upload</Button>
      </>}>
        <input ref={input} type="file" accept=".pdf,application/pdf" multiple hidden onChange={(e) => { void upload.run(Array.from(e.target.files ?? [])); e.target.value = '' }} />
        <PickSearchField label="Search PDFs" q={q} setQ={search} onEnter={() => setWords(q)} />
        <ErrorText error={error ?? upload.error} />
        {!files ? !error && <Loading /> : files.length === 0 ? <Empty icon="pdf" text={words.trim() ? 'No matches' : 'No PDFs yet'} /> : (
          <ul className="pdf-recent tiles">
            {files.map((f) => (
              <FileRow key={f.id} menu={menu} file={f}><Link href={pdfHref(f.id)} className="tile">
                <FileTile item={f} sub={`${folderWords(folderOf(f.path))} · ${ago(f.lastAt)}`} />
              </Link></FileRow>
            ))}
          </ul>
        )}
        {shown && (page > 1 || shown.more) && (
          <nav className="pdf-pager" aria-label="Pages">
            <Button disabled={page === 1} onClick={() => setPage(page - 1)}>Previous</Button>
            <span>Page {page}</span>
            <Button disabled={!shown.more} onClick={() => setPage(page + 1)}>Next</Button>
          </nav>
        )}
        {menu.element}
      </Page>
      {zone.over !== null && <DropOverlay fixed text="Upload PDFs" />}
      {uploader.elements}
      {tool === 'open' && <PickFiles title="Open a PDF" action="Open" accept={isPdfItem} start="/" onClose={close} onPick={([it]) => navigate(pdfHref(it.id), true)} />}
      {tool === 'new' && !folder && <PickFolder title="New PDF in" action="Here" onClose={close} onPick={setFolder} />}
      {tool === 'new' && folder && <NewPdf folder={folder} onClose={close} onDone={(it) => open(it.id)} />}
      {tool === 'merge' && <MergeDialog onClose={close} onDone={open} />}
      {tool === 'convert' && currentBoot()?.pdf?.convert && <ConvertDialog onClose={close} onDone={open} />}
    </div>
  )
}
