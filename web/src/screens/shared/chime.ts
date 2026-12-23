// chime plays two short notes through Web Audio (no sound file to fetch):
// a call ringing (talk/call/Layer.tsx, again and again) and someone
// waiting at a meeting's door (meet/Meeting.tsx, once), or a speaker being
// tried (talk/call/hear.ts, into the element that plays on it). A browser
// that holds sound back until a press just stays quiet.
export function chime(ctx: AudioContext, out: AudioNode = ctx.destination) {
  if (ctx.state !== 'running') return
  for (const [at, f] of [[0, 660], [0.25, 880]] as const) {
    const o = ctx.createOscillator()
    const g = ctx.createGain()
    o.frequency.value = f
    g.gain.setValueAtTime(0.0001, ctx.currentTime + at)
    g.gain.exponentialRampToValueAtTime(0.08, ctx.currentTime + at + 0.03)
    g.gain.exponentialRampToValueAtTime(0.0001, ctx.currentTime + at + 0.22)
    o.connect(g).connect(out)
    o.start(ctx.currentTime + at)
    o.stop(ctx.currentTime + at + 0.25)
  }
}
