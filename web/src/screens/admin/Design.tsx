// The design system's catalogue (Administration, Design system; docs/
// design-system.md): every shared component and token, drawn by the real
// components with the real styles, so a change to either shows here before
// it shows across the apps (the frame around it is the shared one). For
// admins and developers; e2e/design-system.spec.ts photographs it in
// light and dark at desktop and phone sizes. Its own chunk, loaded only
// when the section opens.
import { DropOverlay } from '../../ui/dropzone'
import { lazy, Suspense, useLayoutEffect, useState, type ReactNode } from 'react'
import { usePhone } from '../../lib/media'
import { EditorBar } from '../../ui/editorbar'
import { NavTreeRow } from '../../ui/navtree'
import { FindField } from '../../ui/find'
import { Pager } from '../../ui/pager'
import { Sparkline } from '../../ui/sparkline'
import { Icon } from '../../ui/icons'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { SettingRow, SettingsGroup, SettingsPad } from '../../shell/Sections'
import { Copy } from '../../ui/copy'
import { Avatar, Badge, Button, Dialog, Empty, ErrorText, Field, IconButton, Loading, Switch, ask, toast } from '../../ui/ui'
import { PasswordField } from '../../ui/rarer'
import '../../ui/shared.css'
import '../../ui/tip.css'
import '../../ui/sheet.css'
import './design.css'

// The tokens shown as swatches: name and what it is for. Their values are
// read from the page (getComputedStyle), so the catalogue shows the theme
// in use, an organisation's colour included.
const colours: [string, string][] = [
  ['--page-bg', 'Page'], ['--surface', 'Surface'], ['--surface-2', 'Hover'], ['--surface-3', 'Selected'],
  ['--border', 'Divider'], ['--border-dark', 'Edge'], ['--border-strong', 'Control edge'], ['--border-max', 'Field line'],
  ['--text', 'Text'], ['--muted', 'Muted'], ['--brand', 'Brand'], ['--accent', 'Accent'], ['--accent-hover', 'Accent hover'],
  ['--accent-soft', 'Accent soft'], ['--accent-soft-text', 'Accent soft text'], ['--danger', 'Danger'], ['--danger-soft', 'Danger soft'],
  ['--danger-fill', 'Danger fill'], ['--ok', 'Success'], ['--ok-soft', 'Success soft'], ['--warn', 'Warning'], ['--warn-soft', 'Warning soft'],
  ['--favourite', 'Favourite'], ['--focus', 'Focus'], ['--paper', 'Paper'], ['--media-bg', 'Media'],
]
const sizes = [100, 200, 300, 400, 500, 600, 700, 800]
const radii = ['--radius-xs', '--radius-sm', '--radius', '--radius-lg', '--radius-pill']
const shadows = [2, 4, 8, 16, 28, 64]

// Swatch is one colour token with its name and its value as computed now.
function Swatch({ token, name }: { token: string; name: string }) {
  const [value, setValue] = useState('')
  // Measured after paint so the value is the one the page draws (the
  // theme stylesheet and the colour scheme applied).
  useLayoutEffect(() => setValue(getComputedStyle(document.documentElement).getPropertyValue(token).trim()), [token])
  return (
    <div className="ds-swatch">
      <span className="ds-chip" style={{ background: `var(${token})` }} />
      <span className="ds-swatch-text"><span>{name}</span><code>{token}</code><span className="muted">{value}</span></span>
    </div>
  )
}

function Group({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="ds-group" aria-label={title}>
      <h2>{title}</h2>
      <div className="ds-body">{children}</div>
    </section>
  )
}

// The emoji picker, its own chunk as everywhere it is used.
const EmojiPicker = lazy(() => import('../../ui/emoji/Picker'))
// The outline tree (ui/outline), its own chunk as in the reader and the PDF view.
const OutlineTree = lazy(() => import('../../ui/outline/OutlineTree'))
// A book's contents for the sample: the entry on page 4 is the one read.
const OUTLINE_SAMPLE = [
  { title: 'Preface' },
  { title: 'Part 1: Éléments', children: [{ title: 'Chapter 1', children: [{ title: 'Points and lines' }] }, { title: 'Chapter 2' }] },
  { title: 'Index' },
]
const samplePages = async () => [1, 2, 3, 4, 6, 9]

const menu: MenuAction[] = [
  { label: 'Open', icon: 'file', run: () => {} },
  { label: 'Rename', icon: 'notes', run: () => {} },
  { label: 'Favourite', icon: 'check', run: () => {}, checked: true },
  'sep',
  { label: 'Delete', icon: 'x', run: () => {}, danger: true },
]

export function Design() {
  const [on, setOn] = useState(true)
  const [dialog, setDialog] = useState(false)
  const [find, setFind] = useState('')
  const [page, setPage] = useState(2)
  // The editor page: a dialog on a computer, a page with its bar on a phone.
  const [editor, setEditor] = useState<string | null>(null)
  const phone = usePhone()
  const [menuAt, setMenuAt] = useState<{ x: number; y: number } | null>(null)
  const [tab, setTab] = useState('one')
  const [seg, setSeg] = useState('week')
  const [emojiAt, setEmojiAt] = useState<DOMRect | null>(null)
  const [emoji, setEmoji] = useState('🙂')
  return (
    <div className="ds">
      <Group title="Colour">
        <div className="ds-swatches">{colours.map(([t, n]) => <Swatch key={t} token={t} name={n} />)}</div>
      </Group>

      <Group title="Type">
        {sizes.map((n) => <p key={n} className="ds-type" style={{ fontSize: `var(--font-size-${n})` }}>Hearth {n}<code>--font-size-{n}</code></p>)}
        <p className="ds-type"><strong>Semibold</strong> and regular, <span className="muted">muted</span>, <a className="ds-link" href="#type">a link</a>, <code>code</code></p>
      </Group>

      <Group title="Corners and elevation">
        <div className="ds-tiles">
          {radii.map((r) => <div key={r} className="ds-tile" style={{ borderRadius: `var(${r})` }}><code>{r}</code></div>)}
        </div>
        <div className="ds-tiles">
          {shadows.map((s) => <div key={s} className="ds-tile ds-raised" style={{ boxShadow: `var(--shadow-${s})` }}><code>--shadow-{s}</code></div>)}
        </div>
      </Group>

      <Group title="Buttons">
        <div className="row ds-wrap">
          <Button kind="primary">Primary</Button>
          <Button>Secondary</Button>
          <Button kind="ghost">Subtle</Button>
          <Button kind="danger">Delete</Button>
          <Button icon="plus">With icon</Button>
          <Button disabled>Disabled</Button>
          <Button kind="primary" busy>Busy</Button>
          <IconButton icon="more" label="More" />
          <IconButton icon="settings" label="Settings" />
        </div>
      </Group>

      <Group title="Fields">
        <div className="ds-form stack">
          <Field label="Name" placeholder="Ada Lovelace" />
          <Field label="Email" defaultValue="not an address" error="Enter an email address" />
          <Field label="Disabled" defaultValue="" placeholder="Waiting on another choice" disabled />
          <div className="field"><span className="field-name">Read only</span><span className="field-value">A value that cannot change</span></div>
          <PasswordField label="Password" defaultValue="a long password" />
          <div className="field"><label htmlFor="ds-select">Choice</label><select id="ds-select" defaultValue="b"><option value="a">First</option><option value="b">Second</option></select></div>
          <div className="field"><label htmlFor="ds-text">Notes</label><textarea id="ds-text" rows={3} defaultValue="Several lines of text." /></div>
          <div className="search-field"><input aria-label="Search" placeholder="Search" /></div>
          <ErrorText error={new Error('x')} />
        </div>
      </Group>

      <Group title="Choices">
        <div className="row ds-wrap">
          <Switch checked={on} onChange={setOn} label="A setting" />
          <Switch checked={!on} onChange={(v) => setOn(!v)} label="Another setting" />
          <label className="check-row"><input type="checkbox" defaultChecked /> Checked</label>
          <label className="check-row"><input type="checkbox" /> Not checked</label>
        </div>
        <fieldset className="choice">
          <legend>One of a few</legend>
          <label><input type="radio" name="ds-radio" defaultChecked /> Day</label>
          <label><input type="radio" name="ds-radio" /> Week</label>
        </fieldset>
        <div className="segmented ds-start" role="tablist" aria-label="View">
          {['day', 'week', 'month'].map((s) => <button key={s} role="tab" aria-selected={seg === s} onClick={() => setSeg(s)}>{s[0].toUpperCase() + s.slice(1)}</button>)}
        </div>
      </Group>

      <Group title="Tabs">
        <div className="tabs" role="tablist" aria-label="Tabs">
          {['one', 'two', 'three'].map((t) => <button key={t} role="tab" aria-selected={tab === t} onClick={() => setTab(t)}>Tab {t}</button>)}
        </div>
      </Group>

      <Group title="Badges, avatars, chips">
        <div className="row ds-wrap">
          <Badge>Neutral</Badge><Badge tone="accent">Accent</Badge><Badge tone="ok">Done</Badge><Badge tone="warn">Waiting</Badge>
          <Avatar name="Ada Lovelace" /><Avatar name="Grace Hopper" size={40} />
          <span className="chips"><span className="chip">Work<button type="button" aria-label="Remove Work">×</button></span></span>
        </div>
        <Copy value="hearth-example-token" label="Token" />
      </Group>

      <Group title="Pages of a list">
        <FindField label="Search people" value={find} onChange={setFind} />
        <Pager page={page} shown={page === 25 ? 40 : 50} total={1240} onPage={setPage} />
      </Group>

      <Group title="Sparklines">
        <div className="ds-sparks">
          <Sparkline values={[12, 18, 15, 30, 26, 41, 38, 22, 19, 25, 31, 28]} max={100} label="Processors, last hour" />
          <Sparkline values={[0, 0, 1, 0, 3, 0, 0, 2, 0, 0]} tone="warn" label="Errors a minute, last hour" />
        </div>
      </Group>

      <Group title="Menus, dialogs, toasts">
        <div className="row ds-wrap">
          <Button onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setMenuAt({ x: r.left, y: r.bottom + 4 }) }}>Open menu</Button>
          <Button onClick={() => setDialog(true)}>Open dialog</Button>
          <Button onClick={() => setEditor('Team lunch')}>Open editor page</Button>
          <Button onClick={() => void ask('This cannot be undone.', 'Delete')}>Ask</Button>
          <Button onClick={() => toast('Moved to Trash', { label: 'Undo', run: () => {} })}>Show toast</Button>
        </div>
        {menuAt && <RowMenu at={menuAt} actions={menu} close={() => setMenuAt(null)} />}
        <Dialog open={dialog} title="Rename" onClose={() => setDialog(false)}>
          <div className="stack">
            <Field label="Name" defaultValue="Report.docx" />
            <div className="actions"><Button kind="ghost" onClick={() => setDialog(false)}>Cancel</Button><Button kind="primary" onClick={() => setDialog(false)}>Rename</Button></div>
          </div>
        </Dialog>
        <Dialog open={editor !== null} title="Edit event" page="close" onClose={() => setEditor(null)}
          guard={() => (editor === 'Team lunch' ? true : ask('Discard your changes?', 'Discard'))}
          action={<Button kind="primary" onClick={() => setEditor(null)}>Save</Button>}>
          <div className="stack">
            <Field label="Title" value={editor ?? ''} onChange={(e) => setEditor(e.target.value)} />
            <Field label="Location" defaultValue="Canteen" />
            {/* On a phone Save is in the bar on top. */}
            {!phone && <div className="actions"><Button kind="primary" onClick={() => setEditor(null)}>Save</Button></div>}
          </div>
        </Dialog>
      </Group>

      <Group title="Editor bar">
        <EditorBar lead={<IconButton icon="back" label="Back to the list" />} title="New contact">
          <Button kind="primary">Save</Button>
        </EditorBar>
      </Group>

      <Group title="Emoji picker">
        <div className="row ds-wrap">
          <Button onClick={(e) => setEmojiAt(e.currentTarget.getBoundingClientRect())}>Emoji {emoji}</Button>
        </div>
        {emojiAt && (
          <Suspense fallback={null}>
            <EmojiPicker anchor={emojiAt} label="Emoji" quick={['👍', '❤️', '😂']} pressed={new Set([emoji])} onPick={setEmoji} onClose={() => setEmojiAt(null)} />
          </Suspense>
        )}
      </Group>

      <Group title="Dropping files">
        <div className="ds-drop"><DropOverlay text="Upload to Documents › Taxes" /></div>
      </Group>

      <Group title="Navigation tree">
        <NavTreeSample />
      </Group>

      <Group title="Outline tree">
        <div className="ds-outline">
          <Suspense fallback={null}>
            <OutlineTree items={OUTLINE_SAMPLE} label="Contents" placesOf={samplePages} at={4} showPlace onPick={() => {}} />
          </Suspense>
        </div>
      </Group>

      <Group title="Tooltips">
        <div className="row ds-wrap">
          <a href="#tooltips" className="chip" data-tip="Documents › Taxes">Budget 2026.xlsx</a>
        </div>
      </Group>

      <Group title="Settings pages">
        <SettingsSample />
      </Group>

      <Group title="Lists and cards">
        <div className="cards">
          <div className="card" data-surface="card">
            <div className="card-head"><h2>Card</h2><a className="card-link" href="#lists">All</a></div>
            <ul className="list compact">
              {['Report.docx', 'Budget.xlsx', 'Photo.png'].map((n) => (
                <li key={n}><span className="list-main"><span className="list-icon"><Icon name="file" /></span><span className="list-text"><span className="list-title">{n}</span><span className="list-meta muted">Just now</span></span></span></li>
              ))}
            </ul>
          </div>
          <div className="card" data-surface="card"><Empty icon="folder" text="No files" /></div>
          <div className="card" data-surface="card"><Loading /><div className="skeleton" /></div>
        </div>
      </Group>
    </div>
  )
}

// SettingsSample: ui/settings's group of rows, as every Settings and
// Administration page builds them (the page's head is the frame's own).
function SettingsSample() {
  const [on, setOn] = useState(true)
  return (
    <div className="stack ds-settings">
      <SettingsGroup title="Group" action={<Button kind="ghost">Reset</Button>}>
        <SettingRow icon="bell" title="A switch" detail="What it is set to, in Caption1">
          <Switch label="A switch" checked={on} onChange={setOn} />
        </SettingRow>
        <SettingRow icon="shield" title="A state and an action" detail="3 of 10 left">
          <Badge tone="ok">On</Badge><Button>Change</Button>
        </SettingRow>
        <SettingsPad><Field label="A field in the card" defaultValue="Text" /></SettingsPad>
      </SettingsGroup>
    </div>
  )
}

// NavTreeSample: ui/navtree's rows (depth, fold), as References'
// collections use them; the second row folds the third.
function NavTreeSample() {
  const [open, setOpen] = useState(true)
  return (
    <nav className="ds-navtree" aria-label="Tree sample">
      <NavTreeRow name="Thesis" icon="folder" href="#navigation-tree" depth={0} fold={{ open, toggle: () => setOpen(!open) }} count={12} />
      {open && <NavTreeRow name="Chapter 1" icon="folder" href="#navigation-tree" depth={1} active count={4} />}
      <NavTreeRow name="Grant" icon="folder" href="#navigation-tree" depth={0} count={7} />
    </nav>
  )
}
