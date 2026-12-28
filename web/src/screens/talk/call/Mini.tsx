// The small call, in a corner while the person reads elsewhere
// (LiveView.tsx, which keeps playing the others' sound). Its own chunk: a
// meeting's page never shows it.
import { Ctl, Stage } from './LiveView'
import * as live from './live'
import { RecordingMark, useRecording } from './recorded'
import './mini.css'

export default function Mini({ l, status }: { l: live.Live; status: string }) {
  const recorded = useRecording()
  return (
    <div className="call-mini" data-surface="card" role="region" aria-label={`Call: ${l.title}`}>
      <Stage tiles={live.tiles()} grid={false} mini />
      <div className="call-mini-bar">
        {recorded && <RecordingMark />}
        <span className="call-mini-title">{status || l.title}</span>
        <Ctl icon={l.mic ? 'micOn' : 'micOff'} label={l.mic ? 'Mute' : 'Unmute'} on={!l.mic} onClick={live.toggleMic} />
        <Ctl icon="expand" label="Open the call" onClick={() => live.setFull(true)} />
        <Ctl icon="hangUp" label="Leave" danger onClick={live.hangUp} />
      </div>
    </div>
  )
}
