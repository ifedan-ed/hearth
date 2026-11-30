// The admins' notice while the virus scanner does not answer (shown by
// ScannerBanner.tsx, which listens for it): loaded only when it shows.
import { Link } from '../lib/router'
import { Icon } from '../ui/icons'
import './scanner-notice.css'

export default function ScannerNotice() {
  return (
    <div className="scanner-banner" role="alert">
      <Icon name="shield" size={20} />
      <span>Virus scanner not answering: uploads are refused</span>
      <Link href="/admin/scan">Details</Link>
    </div>
  )
}
