// Guard keeps a failure inside what failed. An error thrown while React
// draws, caught by nothing, takes the whole page away: the header, the
// screen, everything (a blank page; lib/stale.ts tells the one that did
// it). The shell puts a Guard around the open screen and another around
// a header panel, so the header and the rest stay and the place that
// failed says so with a way on; the app's own (main.tsx) covers the
// shell itself.
import { Component, type ReactNode } from 'react'
import { report } from '../lib/errors'
import { Icon } from '../ui/icons'
import { Button } from '../ui/ui'

// at: where the person is (the path). A change of it tries the children
// again, so going elsewhere leaves the failure behind.
type Props = { at?: string; children: ReactNode }

export class Guard extends Component<Props, { failed: boolean }> {
  state = { failed: false }

  static getDerivedStateFromError() {
    return { failed: true }
  }

  // React hands a caught error to no window listener, so the error
  // tracker hears of it here.
  componentDidCatch(e: unknown) {
    const err = e as { message?: unknown; stack?: string } | null
    report(String(err?.message ?? e), err?.stack)
  }

  componentDidUpdate(was: Props) {
    if (this.state.failed && was.at !== this.props.at) this.setState({ failed: false })
  }

  render() {
    if (!this.state.failed) return this.props.children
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
