// The PDF app (/pdf): its frame and navigation (New PDF, the PDFs one
// worked on lately, the tools that start without a document, then what
// other modules add: Signing), around the recent PDFs or a guest's view.
// ?tool=merge, convert or new opens that tool's dialog.
import { useEffect, useState } from 'react'
import { currentBoot } from '../../lib/boot'
import { Link, navigate, useSearch } from '../../lib/router'
import { useSeen } from '../../lib/seen'
import { HostedNav } from '../../shell/HostedNav'
import type { ScreenProps } from '../../shell/modules'
import { useRegistry } from '../../shell/registry'
import { Icon } from '../../ui/icons'
import { AppFrame, AppNavigation, NavItem } from '../../ui/layout'
import { Button, Empty, ErrorText, Loading, Page } from '../../ui/ui'
import { folderOf, pdfApi, size, type FileNode } from './api'
import { ConvertDialog, MergeDialog, NewPdf } from './Dialogs'
import { FileRow, useFileMenu } from '../files/filemenu'
import { PickFolder } from '../files/PickFolder'

type Tool = 'new' | 'merge' | 'convert' | ''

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
        <NavItem key={e.id} name={e.title} icon={e.icon} href={e.href} active={!hosted && e.id === (tool === 'new' || tool === '' ? 'recent' : tool)} />
      ))}
      <HostedNav host="pdf" path={path} boot={boot} />
    </AppNavigation>
  )
  return <AppFrame navigation={navigation}>{hosted ? <hosted.view {...props} /> : <Recent tool={tool} />}</AppFrame>
}

const pdfHref = (id: number) => `/pdf/${id}`

// Recent is the PDF home's own view: the PDFs worked on lately, with the
// open tool's dialog over it.
function Recent({ tool }: { tool: Tool }) {
  const [recent, setRecent] = useSeen<FileNode[] | null>('pdfs', null)
  const [error, setError] = useState<unknown>(null)
  const [folder, setFolder] = useState('')
  const load = () => void pdfApi.recent().then((r) => setRecent(r.files), setError)
  useEffect(load, [])
  const open = (id: number) => navigate(pdfHref(id))
  // Files' own menu on each.
  const menu = useFileMenu(load, (it) => open(it.id))
  const files = recent && menu.fix(recent)
  const close = () => { setFolder(''); navigate('/pdf', true) }
  return (
    // On a phone the navigation (and its New PDF) is folded away, so the
    // page's head offers it too.
    <Page title="Recent PDFs" action={<span className="only-phone"><Button kind="primary" icon="plus" onClick={() => navigate('/pdf?tool=new')}>New PDF</Button></span>}>
      <div className="pdf-home">
        <ErrorText error={error} />
        {files === null ? <Loading /> : files.length === 0 ? <Empty icon="pdf" text="No PDFs yet" /> : (
          <ul className="pdf-recent">
            {files.map((f) => (
              <FileRow key={f.id} menu={menu} file={f}><Link href={pdfHref(f.id)}>
                <Icon name="pdf" size={24} /><span className="pdf-recent-name">{f.name}</span>
                <span className="muted">{folderOf(f.path)}</span><span className="muted">{size(f.size)}</span>
              </Link></FileRow>
            ))}
          </ul>
        )}
        {menu.element}
      </div>
      {tool === 'new' && !folder && <PickFolder title="New PDF in" action="Here" onClose={close} onPick={setFolder} />}
      {tool === 'new' && folder && <NewPdf folder={folder} onClose={close} onDone={(it) => open(it.id)} />}
      {tool === 'merge' && <MergeDialog onClose={close} onDone={open} />}
      {tool === 'convert' && currentBoot()?.pdf?.convert && <ConvertDialog onClose={close} onDone={open} />}
    </Page>
  )
}
