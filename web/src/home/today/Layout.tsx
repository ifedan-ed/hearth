// Home, "Today": a personal daily page. The date and greeting with one
// line that counts the day, then solid bordered cards of unequal weight,
// as a front page is laid out: what is next (large), what is due, unread
// mail, notes, and the files one was working on as pictures.
//
// The counted line is worked out here from the page's own data, and
// "Summarise my day" only opens the Copilot with that question: no model
// is called to draw this page.
import { mdiTune } from '../glyphs'
import { Link } from '../../lib/router'
import { Icon } from '../../ui/icons'
import type { LayoutProps } from '../load'
import { daysOff, dueDate, FileMenus, FirstSteps, firstName, fresh, Glyph, greeting, isGuest, longDate, setHomeZone, Slot, startOf, useUpload } from '../parts'
import './today.css'

// The question "Summarise my day" puts to the Copilot.
const ASK = 'Summarise my day: my events today, what is due and my unread mail.'

// counted is the line under the greeting: today's events, what is due
// today or overdue (tasks and cards), unread mail.
export function counted(data: LayoutProps['data'], unread: number, now = new Date()): string {
  const today = (data.events ?? []).filter((e) => daysOff(startOf(e), now) <= 0).length
  const due = [...(data.tasks ?? []).map((t) => dueDate(t.due)), ...(data.cards ?? []).map((c) => new Date(c.dueAt))].filter((d) => d && daysOff(d, now) <= 0).length
  return [today ? `${today} ${today === 1 ? 'event' : 'events'} today` : 'Nothing planned today', ...(due ? [`${due} due`] : []), ...(unread ? [`${unread} unread`] : [])].join(' · ')
}

export default function TodayLayout({ boot, data, sections, steps, reload, customize }: LayoutProps) {
  // Dates and times in the person's Hearth zone (parts.tsx).
  setHomeZone(data.zone)
  const upload = useUpload(reload, !isGuest(boot))
  const now = new Date()
  const slot = (name: string) => <Slot name={name} sections={sections} boot={boot} data={data} reload={reload} />
  return (
    <FileMenus reload={reload}>
    <div className="hm hmc" {...upload.area}>
      <div className="hm-wrap">
        <header className="hmc-hero">
          <p className="hmc-date">{longDate(now)}</p>
          <h1>{greeting(now)}, {firstName(boot)}</h1>
          <p className="hmc-sum">
            <span>{counted(data, boot.mailUnread, now)}</span>
            {boot.copilot && <Link href={`/copilot?ask=${encodeURIComponent(ASK)}`} className="hmc-ask"><Icon name="sparkles" size={18} />Summarise my day</Link>}
          </p>
          <button type="button" className="hm-icon-btn hmc-tune" aria-label="Customize" onClick={customize}><Glyph d={mdiTune} /></button>
        </header>
        {upload.field}
        {upload.failed && <p className="hm-failed" role="alert">{upload.failed}</p>}
        {upload.overlay}
        <div className="hmc-grid">
          <div className="hmc-col">{fresh(boot, steps, data) && <div className="hmc-card" data-surface="card"><FirstSteps steps={steps} data={data} title="Start here" pick={upload.pick} /></div>}{slot('lead')}</div>
          <div className="hmc-col">{slot('mid')}</div>
          <div className="hmc-col">{slot('side')}</div>
        </div>
        <div className="hmc-foot">{slot('foot')}</div>
      </div>
    </div>
    </FileMenus>
  )
}
