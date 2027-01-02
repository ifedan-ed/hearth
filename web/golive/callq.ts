// The call sampler of the go-live call checks (calls.spec.ts between two
// browsers, talk-matrix.spec.ts with the phone apps): every second the
// page's status line and the stats of the others' tracks and of the
// connection, kept in the page (window.callq), and their summary over a
// stretch of time.
import type { Page } from '@playwright/test'

// sample starts the page's own sampler: every second, the status line
// and the stats of the others' tracks and of the connection (the call's
// LiveKit room is globalThis.hearthCall, live.ts).
export async function sample(page: Page) {
  // Once per page: a page that already samples (window.callq) is left as it is.
  await page.evaluate(() => {
    if ((window as unknown as { callq?: unknown }).callq) return
    type Row = Record<string, unknown>
    const w = window as unknown as { callq: Row[]; hearthCall?: any }
    w.callq = []
    setInterval(async () => {
      const row: Row = { t: Date.now(), status: document.querySelector('.call-status')?.textContent ?? '', vis: document.visibilityState, inCall: !!document.querySelector('.call-full') }
      // The other's picture as the page draws it: the main tile's size.
      const v = document.querySelector<HTMLVideoElement>('.call-main video, .call-stage.grid .call-tile:not([data-identity="' + (w.hearthCall?.localParticipant.identity ?? '') + '"]) video')
      row.box = v ? `${v.clientWidth}x${v.clientHeight}` : ''
      const room = w.hearthCall
      if (room) {
        row.state = room.state
        // Local to the page and its test. The report keeps only timestamps
        // when all expected peers were here with the lock on screen.
        if (row.inCall && room.state === 'connected' && document.querySelector('.call-full .call-lock') &&
            !/Connecting|Reconnecting|Calling|Waiting for|Call ended/i.test(String(row.status))) {
          row.present = Array.from(room.remoteParticipants.values(), (p: any) => p.name).sort()
        }
        // What arrived from each of the others, from nothing: in a group,
        // one of them may be silent or without a picture all along.
        const people: Record<string, { audioBytes: number; energy: number; frames: number }> = {}
        row.people = people
        for (const p of room.remoteParticipants.values()) {
          const from = (people[p.identity] ??= { audioBytes: 0, energy: 0, frames: 0 })
          for (const pub of p.trackPublications.values()) {
            const kind = pub.kind as string
            row[`${kind}Subscribed`] = pub.isSubscribed
            const t = pub.track
            // Each of the others' tracks as LiveKit has it: subscribed,
            // enabled, muted, a track object, its stream state.
            row.pubs = `${row.pubs ?? ''}${pub.source}:${pub.isSubscribed ? 'S' : '-'}${pub.isEnabled ? 'E' : '-'}${pub.isMuted ? 'M' : '-'}${t ? 'T' : '-'}:${pub.streamState ?? ''} `
            if (!t || pub.source === 'screen_share') continue
            const rep: RTCStatsReport | undefined = await t.getRTCStatsReport().catch(() => undefined)
            rep?.forEach((s: any) => {
              if (s.type === 'inbound-rtp') {
                row[`${kind}Stream`] = `${row[`${kind}Stream`] ?? ''}/${pub.trackSid}/${s.ssrc}`
                row[`${kind}Bytes`] = ((row[`${kind}Bytes`] as number) ?? 0) + (s.bytesReceived ?? 0)
                row[`${kind}Lost`] = ((row[`${kind}Lost`] as number) ?? 0) + (s.packetsLost ?? 0)
                if (kind === 'video') {
                  // The smallest and slowest of the others' pictures.
                  row.width = Math.min((row.width as number) ?? Infinity, s.frameWidth ?? 0)
                  row.height = Math.min((row.height as number) ?? Infinity, s.frameHeight ?? 0)
                  row.fps = Math.min((row.fps as number) ?? Infinity, s.framesPerSecond ?? 0)
                  from.frames += s.framesDecoded ?? 0
                } else {
                  from.audioBytes += s.bytesReceived ?? 0
                  from.energy += s.totalAudioEnergy ?? 0
                  row.concealed = ((row.concealed as number) ?? 0) + (s.concealedSamples ?? 0)
                  row.samples = ((row.samples as number) ?? 0) + (s.totalSamplesReceived ?? 0)
                }
              }
            })
            if (rep && !row.path) {
              const all = [...(rep as any).values()]
              const pair = all.find((s: any) => s.type === 'candidate-pair' && (s.selected || (s.nominated && s.state === 'succeeded')))
              const local = pair && all.find((s: any) => s.id === pair.localCandidateId)
              if (local) row.path = `${local.candidateType}/${local.protocol}${local.relayProtocol ? '/' + local.relayProtocol : ''}`
            }
          }
        }
      }
      // What this page's camera sends, layer by layer.
      const cam = room?.localParticipant.getTrackPublication('camera')?.track
      const out: RTCStatsReport | undefined = cam ? await cam.getRTCStatsReport().catch(() => undefined) : undefined
      out?.forEach((s: any) => {
        if (s.type === 'outbound-rtp') row.sent = `${row.sent ?? ''}${s.rid ?? '-'}:${s.active === false ? 'off' : 'on'}:${s.frameWidth ?? 0}:${s.bytesSent ?? 0}:${s.qualityLimitationReason ?? ''} `
      })
      w.callq.push(row)
    }, 1000)
  })
}

export type Sum = {
  who: string; seconds: number; reconnectingTimes: number; reconnectingSeconds: number
  audioKbps: number; videoKbps: number; audioOk: boolean; videoOk: boolean
  width: number; height: number; fps: number; audioLost: number; videoLost: number; concealedPct: number; paths: string[]
  detail: { pubs?: string; sent?: string; vis?: string; box?: string }
}

// summary reads the page's samples from `from` on (until `to`, and only
// those taken in a call when `inCall`): Reconnecting counted
// as it appears (one each time it turns on), the media over the whole
// stretch.
export async function summary(page: Page, who: string, from: number, to = Infinity, inCall = false): Promise<Sum> {
  const rows = ((await page.evaluate(() => (window as unknown as { callq?: Record<string, any>[] }).callq)) ?? [])
    .filter((r) => r.t >= from && r.t < to && (!inCall || r.inCall))
    .sort((a, b) => a.t - b.t)
  if (rows.length === 0) rows.push({ t: from })
  let times = 0, secs = 0, was = false
  for (const r of rows) {
    const on = /Reconnecting/.test(r.status)
    if (on && !was) times++
    if (on) secs++
    was = on
  }
  const first = rows.find((r) => r.audioBytes !== undefined) ?? rows[0]
  const last = rows[rows.length - 1]
  const dur = Math.max(1, (last.t - first.t) / 1000)
  // A reconnect starts new counters. A departing track also vanishes
  // before the dialog does. Only compare adjacent readings of one stream.
  const delta = (k: string, stream: string) => {
    let total = 0, ms = 0
    for (let i = 1; i < rows.length; i++) {
      const a = rows[i - 1], b = rows[i]
      if (!a[stream] || b[stream] !== a[stream] || !(b[k] >= a[k]) || b.t <= a.t) continue
      total += b[k] - a[k]
      ms += b.t - a.t
    }
    return { total, ms }
  }
  const kbps = (kind: string) => {
    const { total, ms } = delta(kind + 'Bytes', kind + 'Stream')
    return ms ? Math.round(total * 8 / ms) : 0
  }
  const mid = (k: string) => {
    const v = rows.map((r) => r[k] ?? 0).sort((a: number, b: number) => a - b)
    return v[Math.floor(v.length / 2)] ?? 0
  }
  // Sound arrived and played all along: its bytes and energy grew in
  // each ten-second stretch, from each of the others.
  const people = [...new Set(rows.flatMap((r) => Object.keys(r.people ?? {})))]
  const steady = (k: string) => {
    const of = (i: number, who: string): number => rows[i].people?.[who]?.[k] ?? 0
    for (let i = 10; i < rows.length; i += 10) if (people.some((who) => of(i, who) <= of(i - 10, who))) return false
    return rows.length > 10 && people.length > 0
  }
  const samples = delta('samples', 'audioStream').total
  return {
    who, seconds: Math.round(dur), reconnectingTimes: times, reconnectingSeconds: secs,
    audioKbps: kbps('audio'), videoKbps: kbps('video'),
    audioOk: steady('audioBytes') && steady('energy'), videoOk: steady('frames'),
    width: mid('width'), height: mid('height'), fps: mid('fps'),
    audioLost: delta('audioLost', 'audioStream').total, videoLost: delta('videoLost', 'videoStream').total,
    concealedPct: samples > 0 ? Math.round(delta('concealed', 'audioStream').total / samples * 1000) / 10 : 0,
    paths: [...new Set(rows.map((r) => r.path).filter(Boolean))] as string[],
    detail: { pubs: last.pubs, sent: last.sent, vis: last.vis, box: last.box },
  }
}

