// Signing, inside the PDF app (modules/signing.ts): what one is asked to
// sign, the requests one sent, one's saved signatures and certificates,
// and verifying a signed file. The PDF app draws the frame and the
// navigation; this is the view for an address under /pdf/signing. Signing
// a file oneself and sending one for signing open from Files (and the
// workspace) at /pdf/signing/sign and /pdf/signing/new, both with
// ?file=<id>; a request's draft reopens at /pdf/signing/new?draft=<id>.
import { Suspense } from 'react'
import { match, useSearch } from '../../lib/router'
import { lazyScreen, type ScreenProps } from '../../shell/modules'
import { Loading } from '../../ui/ui'
import './signing.css'

import { Inbox, Sent } from './Lists'
import RequestView from './RequestView'
import Marks from './Marks'
import Certificates from './Certificates'
import Verify from './Verify'

// The two screens that draw PDF pages load pdf.js with them.
const SignYourself = lazyScreen(() => import('./SignYourself'))
const NewRequest = lazyScreen(() => import('./NewRequest'))
const AddSigner = lazyScreen(() => import('./AddSigner'))

// Where Signing's views are (modules/signing.ts, hosted.path).
const base = '/pdf/signing'

export default function Signing({ path }: ScreenProps) {
  const q = new URLSearchParams(useSearch())
  const file = Number(q.get('file')) || 0
  const req = match(`${base}/requests/:id`, path)
  const adding = match(`${base}/requests/:id/add`, path)
  let view = <Inbox />
  if (path === `${base}/sent`) view = <Sent />
  else if (req) view = <RequestView id={Number(req.id)} />
  else if (adding) view = <AddSigner id={Number(adding.id)} />
  else if (path === `${base}/signatures`) view = <Marks />
  else if (path === `${base}/certificates`) view = <Certificates />
  else if (path === `${base}/verify`) view = <Verify file={file} />
  else if (path === `${base}/sign`) view = <SignYourself file={file} />
  else if (path === `${base}/new`) view = <NewRequest file={file} draft={Number(q.get('draft')) || 0} />
  return <Suspense fallback={<Loading />}>{view}</Suspense>
}
