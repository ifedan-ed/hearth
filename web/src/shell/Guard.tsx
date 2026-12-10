// Guard keeps a failure inside what failed. An error thrown while React
// draws, caught by nothing, takes the whole page away: the header, the
// screen, everything (a blank page; lib/stale.ts tells the one that did
// it). The shell puts a Guard around the open screen and another around
// a header panel, so the header and the rest stay and the place that
// failed says so with a way on; the app's own (main.tsx) covers the
// shell itself.
//
// One failure is not said at once: code that could not be fetched (a
// part of a screen loaded on first use, lib/stale.ts). The page loads
// itself again, once, and the Guard waits with the spinner; only when
// that load was already spent does it say so.
import { Component, type ReactNode } from 'react'
import { report } from '../lib/errors'
import { isMissingCode, reloadOnce } from '../lib/stale'
import { Icon } from '../ui/icons'
import { Button, Loading } from '../ui/ui'

// at: where the person is (the path). A change of it tries the children
// again, so going elsewhere leaves the failure behind.
type Props = { at?: string; children: ReactNode }

// failed: something threw. loading: it was missing code and the page may
// yet load again for it (decided in componentDidCatch).
type State = { failed: boolean; loading: boolean }

export class Guard extends Component<Props, State> {
  state: State = { failed: false, loading: false }

  static getDerivedStateFromError(e: unknown): State {
    return { failed: true, loading: isMissingCode(e) }
  }

  // React hands a caught error to no window listener, so the error
  // tracker hears of it here. Missing code that a load of the page is
  // mending is not an error to report.
  componentDidCatch(e: unknown) {
    if (this.state.loading && reloadOnce()) return
    this.setState({ loading: false })
    const err = e as { message?: unknown; stack?: string } | null
    report(String(err?.message ?? e), err?.stack)
  }

  componentDidUpdate(was: Props) {
    if (this.state.failed && was.at !== this.props.at) this.setState({ failed: false, loading: false })
  }

  render() {
    if (!this.state.failed) return this.props.children
    if (this.state.loading) return <Loading />
    return (
      <main className="app-frame no-nav">
        <div className="app-content">
          <div className="empty" role="alert">
            <Icon name="info" />
            <p>This page could not be shown</p>
            <Button onClick={() => location.reload()}>Reload</Button>
          </div>
        </div>
      </main>
    )
  }
}
