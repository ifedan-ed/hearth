// Signing (internal/signing): one's signatures and certificates, signing a
// PDF oneself, requests sent to others, and verifying. It lives inside
// the PDF app: a section of PDF's navigation and its views at
// /pdf/signing/... (the addresses it had as an app, /signing/..., lead
// there). A signer's link, /sign/<token>, is its own page outside the
// app (App.tsx). PDFs get a Signatures section in Files'
// details (their menu there asks for signatures: screens/signing/
// request.ts), and Administration a Signing section (disclosure,
// archive, retention, remote signing service).
import type { Boot } from '../api/client'
import { lazyNamed, lazyScreen, type HearthModule } from '../shell/modules'

import { isPDF } from './pdf'
const screens = () => import('../screens/signing/Signing')
// Guests sign, but send nothing for signing (the server refuses them).
const sends = (b: Boot) => b.user?.kind !== 'guest'

export const signing: HearthModule = {
  id: 'signing', name: 'Signing', icon: 'sign', order: 111, kind: 'part',
  moved: [{ from: '/signing', to: '/pdf/signing' }],
  hosted: {
    host: 'pdf', caption: 'Signing', path: '/pdf/signing', view: lazyScreen(screens),
    nav: [
      { id: 'to-sign', title: 'To sign', icon: 'inbox', href: '/pdf/signing' },
      { id: 'sent', title: 'Sent', icon: 'send', href: '/pdf/signing/sent', also: '/pdf/signing/requests', visible: sends },
      { id: 'new', title: 'Request signatures', icon: 'plus', href: '/pdf/signing/new', visible: sends },
      { id: 'sign', title: 'Sign a PDF', icon: 'sign', href: '/pdf/signing/sign' },
      { id: 'signatures', title: 'My signatures', icon: 'signature', href: '/pdf/signing/signatures' },
      { id: 'certificates', title: 'Certificates', icon: 'shield', href: '/pdf/signing/certificates' },
      { id: 'verify', title: 'Verify', icon: 'circleCheck', href: '/pdf/signing/verify' },
    ],
  },
  admin: [
    { id: 'signing', title: 'Signing', icon: 'sign', order: 70, component: lazyNamed(() => import('../screens/signing/Admin'), 'SigningAdmin') },
  ],
  fileActions: {
    details: [
      { id: 'signatures', label: 'Signatures', order: 35, accepts: (it) => !it.isDir && isPDF(it.name),
        component: lazyNamed(() => import('../screens/signing/FilesTab'), 'SignaturesSection') },
    ],
  },
}
