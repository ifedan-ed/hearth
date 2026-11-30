// The instance's mark: its logo when an admin set one (theming), else its
// name as a plain wordmark. The header uses the header logo. (The
// signed-out pages draw their own lockup: screens/signin/parts.tsx.)
import { theming } from '../lib/theming'

export function Brand({ small }: { small?: boolean }) {
  const t = theming()
  const name = t.name
  const logo = small ? t.logoHeaderUrl || t.logoUrl : t.logoUrl
  return (
    <span className={`brand${small ? ' brand-small' : ''}`}>
      {logo ? <img src={logo} alt={name} /> : <span className="brand-name">{name}</span>}
    </span>
  )
}
