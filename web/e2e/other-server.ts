// A small stand-in for another server that shares with this one (Open
// Cloud Mesh), on 127.0.0.1: the test server reaches it there
// (FEDERATION_ALLOW_INSECURE in scripts/e2e-server.sh). It speaks the
// protocol's first version, which signs nothing, so an offer in its name
// can be posted by the spec itself. It keeps what is sent to it in got,
// and more answers the paths a spec wants besides; false leaves a request
// without an answer.
import { createServer } from 'node:http'
import type { AddressInfo } from 'node:net'

export async function otherServer(more: Record<string, (body: string) => unknown> = {}) {
  let address = ''
  const got: { path: string; body: string }[] = []
  const server = createServer((req, res) => {
    let body = ''
    req.on('data', (b) => { body += b })
    req.on('end', () => {
      const say = (status: number, v: unknown) => { res.writeHead(status, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(v)) }
      const path = req.url ?? ''
      if (path === '/.well-known/ocm') return say(200, { enabled: true, apiVersion: '1.0-proposal1', endPoint: `${address}/ocm`, resourceTypes: [] })
      got.push({ path, body })
      if (more[path]) {
        const answer = more[path](body)
        if (answer !== false) say(200, answer)
      } else say(path === '/ocm/shares' || path === '/ocm/notifications' ? 201 : 404, {})
    })
  })
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok))
  address = `http://127.0.0.1:${(server.address() as AddressInfo).port}`
  return { address, got, close: () => { server.closeAllConnections(); server.close() } }
}
