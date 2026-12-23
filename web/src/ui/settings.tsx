// The parts of a Settings or Administration page (docs/design-system.md,
// "Settings pages"; docs/design.md, "Settings and admin pages"): the
// page's head with its icon and one line of what it holds, groups of
// settings under a heading, each group one card, each row an icon in a
// small tinted tile, the setting's name with its value or state under it,
// and its control at the end. The shared screen (shell/Sections.tsx)
// loads these with every section, so a section's own chunk carries none
// of it; the rules also give the older .setting rows and lists of the
// sections that are not built from these the same look.
//
// Its styles (ui/settings.css) are taken into the sections' shared
// stylesheet (screens/settings/settings.css, by @import), and the parts
// reach the sections through shell/Sections.tsx, which loads both: the
// parts ride in the settings screen's chunk and the styles in the shared
// stylesheet's, so the first page's list of chunks to fetch ahead names
// nothing new (web/size-budget.json; docs/performance.md).
import type { ReactNode } from 'react'
import { Icon, type IconName } from './icons'

// SettingsHead is the page's title row: the navigation's toggle (the
// caller's), the section's icon in its tile, the title and its summary.
export function SettingsHead({ icon, title, summary, lead }: { icon: IconName; title: string; summary?: string; lead?: ReactNode }) {
  return (
    <div className="page-head settings-head">
      {lead}
      <span className="settings-tile settings-tile-lg" aria-hidden><Icon name={icon} size={24} /></span>
      <div className="settings-head-text">
        <h1>{title}</h1>
        {summary && <p>{summary}</p>}
      </div>
    </div>
  )
}

// SettingsGroup is one card of settings under its heading; action sits
// at the heading's end (Add, Reset). Rows inside it are joined by
// dividers; a form or a list inside it fills the card. list: its rows are
// the items of a list (devices), counted by a screen reader.
export function SettingsGroup({ title, action, children, className, label, list }: {
  title?: string; action?: ReactNode; children: ReactNode; className?: string; label?: string; list?: boolean
}) {
  return (
    <section className={`settings-group${className ? ' ' + className : ''}`} aria-label={label ?? title}>
      {(title || action) && (
        <div className="settings-group-head">
          {title && <h2>{title}</h2>}
          {action && <div className="settings-group-action">{action}</div>}
        </div>
      )}
      <div className="settings-card" data-surface="card" role={list ? 'list' : undefined}>{children}</div>
    </section>
  )
}

// SettingRow is one setting: its icon's tile, its name, what it is set
// to or its state under the name (detail), and its control (children).
// `block` puts more under the row (a list of passkeys) inside the same
// row; `as="label"` makes the whole row the control's label; `item` is a
// row of a group that is a list.
export function SettingRow({ icon, title, detail, children, block, as: Tag = 'div', id, item }: {
  icon?: IconName; title: ReactNode; detail?: ReactNode; children?: ReactNode; block?: ReactNode; as?: 'div' | 'label'; id?: string; item?: boolean
}) {
  const row = (
    <>
      <span className="setting-label settings-row-label">
        {icon && <span className="settings-tile" aria-hidden><Icon name={icon} /></span>}
        <span className="settings-row-text">
          <strong id={id}>{title}</strong>
          {detail && <span className="settings-row-detail">{detail}</span>}
        </span>
      </span>
      {children && <span className="settings-row-control">{children}</span>}
    </>
  )
  if (block) {
    return (
      <div className="setting setting-block settings-row">
        <Tag className="setting-row">{row}</Tag>
        {block}
      </div>
    )
  }
  return <Tag className="setting settings-row" role={item ? 'listitem' : undefined}>{row}</Tag>
}

// SettingsPad is a form or text inside a group's card, with the card's
// inner spacing (a row has its own).
export function SettingsPad({ children }: { children: ReactNode }) {
  return <div className="settings-pad">{children}</div>
}
