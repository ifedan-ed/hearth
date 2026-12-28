// Home, "Files first": the way OneDrive and Google Drive open. A small
// greeting and Upload (new things are made in each app: Files' own New
// menu, Calendar's, and so on), then the files one was working on as a list
// that says who did what, what others shared and one's favourites; the
// day (events, tasks, mail, notes) and the storage meter in a side
// column, under the files on a phone.
import { mdiCloudUploadOutline, mdiTune } from '../glyphs'
import type { LayoutProps } from '../load'
import { FileMenus, FirstSteps, firstName, fresh, Glyph, greeting, isGuest, longDate, setHomeZone, Slot, UploadButton, useUpload } from '../parts'
import './files.css'

export default function FilesLayout({ boot, data, sections, steps, reload, customize }: LayoutProps) {
  // Dates and times in the person's Hearth zone (parts.tsx).
  setHomeZone(data.zone)
  const guest = isGuest(boot)
  const upload = useUpload(reload, !guest, data.uploadFolder)
  const slot = (name: string) => <Slot name={name} sections={sections} boot={boot} data={data} reload={reload} />
  return (
    <FileMenus reload={reload}>
    <div className="hm hma" {...upload.area}>
      <div className="hm-wrap">
        <header className="hma-top">
          <div><h1>{greeting()}, {firstName(boot)}</h1><p className="hm-sub">{longDate(new Date())}</p></div>
          <button type="button" className="hm-icon-btn" aria-label="Customize" onClick={customize}><Glyph d={mdiTune} /></button>
        </header>
        {!guest && <div className="hm-actions hma-actions">
          <UploadButton upload={upload} />
        </div>}
        {upload.field}
        {upload.overlay}
        <div className="hma-cols">
          <div className="hma-main">
            {fresh(boot, steps, data) && <FirstSteps steps={steps} data={data} title="Get started" pick={upload.pick} />}
            {!guest && !data.recentFiles?.length && !data.started.files && (
              <button type="button" className={`hma-drop${upload.over ? ' over' : ''}`} onClick={upload.pick}>
                <Glyph d={mdiCloudUploadOutline} size={40} />
                <span className="hm-name">Drop files here</span>
                <span className="hm-sub">or choose them</span>
              </button>
            )}
            {slot('main')}
          </div>
          <aside className="hma-side" aria-label="Today">{slot('side')}</aside>
        </div>
      </div>
    </div>
    </FileMenus>
  )
}
