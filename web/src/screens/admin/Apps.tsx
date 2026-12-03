// Administration, Get the apps: Hearth's own native app builds, served
// from the releases folder the release script fills (internal/appreleases).
// One part per app (Hearth, then Hearth Talk, each numbering its builds on
// its own), and in each, per platform the latest build first, older ones
// below; Android's are
// downloads, iOS's install through an itms-services link whose short-lived
// token lets iOS's installer fetch the build without the browser's
// cookies.
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { when } from '../../lib/format'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { Button, Empty, ErrorText, Loading, useAction } from '../../ui/ui'
import { size } from '../files/paths'
import '../settings/settings.css'
import '../../ui/shared.css'
import './apps.css'

type Release = Schemas['Release']

// The apps, in the order shown. Hearth Talk is an app of its own.
const apps = [
  { id: 'hearth', title: 'Hearth' },
  { id: 'talk', title: 'Hearth Talk' },
] as const

const platforms = [
  { id: 'android', title: 'Android' },
  { id: 'ios', title: 'iOS' },
] as const

// fileURL is a build's download address. The path goes in as one escaped
// segment, as the apps' own client sends it.
const fileURL = (r: Release) => `/api/v1/apps/native/release-files/${encodeURIComponent(r.file)}`

export function Apps() {
  const { data } = useData(() => api<Schemas['ReleasesOutputBody']>('GET', '/apps/native/releases'))
  useUsable(data !== null)
  const install = useAction(async (r: Release) => {
    const { url } = await api<Schemas['InstallLinkOutputBody']>('POST', '/apps/native/releases/ios/install-link', { app: r.app, build: r.build })
    window.location.href = url
  })
  if (!data) return <Loading />
  const releases = data.releases ?? []
  if (releases.length === 0) return <Empty icon="device" text="No builds" />
  // Shown only when both apps have builds, so a Hearth with Hearth's
  // alone reads as it always did.
  const titled = apps.filter((a) => releases.some((r) => r.app === a.id)).length > 1
  return (
    <div className="stack">
      <ErrorText error={install.error} />
      {apps.map((a) => {
        const ofApp = releases.filter((r) => r.app === a.id)
        if (ofApp.length === 0) return null
        return (
          <div key={a.id} className="stack" aria-label={a.title}>
            {titled && <h2 className="apps-app">{a.title}</h2>}
            {platforms.map((p) => <PlatformBuilds key={p.id} label={titled ? `${a.title} ${p.title}` : p.title} platform={p} list={ofApp.filter((r) => r.platform === p.id)} install={install} />)}
          </div>
        )
      })}
    </div>
  )
}

// PlatformBuilds is one app's builds for one platform: the latest, then
// the older ones. Android's are downloads; iOS's install through a link.
// label names the section and its lists ("iOS", or "Hearth Talk iOS" when
// both apps have builds).
function PlatformBuilds({ label, platform, list, install }: {
  label: string
  platform: (typeof platforms)[number]
  list: Release[]
  install: ReturnType<typeof useAction<[Release]>>
}) {
  if (list.length === 0) return null
  const [latest, ...older] = list
  const row = (r: Release, primary: boolean) => (
    <li key={r.file}>
      <span className="list-main">
        <span className="list-icon"><Icon name="device" /></span>
        <span className="list-text">
          <span className="list-title">{r.version} ({r.build})</span>
          <span className="muted">{[when(r.date), size(r.size), r.commit].filter(Boolean).join(' · ')}</span>
        </span>
      </span>
      {platform.id === 'android' ? (
        <a className={`btn btn-${primary ? 'primary' : 'secondary'}`} href={fileURL(r)} download>
          <Icon name="download" size={18} /><span>Download</span>
        </a>
      ) : (
        <Button kind={primary ? 'primary' : 'secondary'} icon="download" busy={install.busy} onClick={() => void install.run(r)}>Install</Button>
      )}
    </li>
  )
  return (
    <section className="apps-platform" aria-label={label}>
      <h2 className="section-title">{platform.title}</h2>
      <ul className="list" aria-label={`${label} latest`}>{row(latest, true)}</ul>
      {older.length > 0 && (
        <>
          <h3 className="apps-older">Older versions</h3>
          <ul className="list" aria-label={`${label} older versions`}>{older.map((r) => row(r, false))}</ul>
        </>
      )}
    </section>
  )
}
