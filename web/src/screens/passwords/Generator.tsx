// The generator: a password or a passphrase with options, made anew on
// every change, copied with one click. As its own page (the navigation's
// Generator) and as a dialog from the editor's password field ("Use").
import { useEffect, useState } from 'react'
import { Button, Dialog, IconButton, Page } from '../../ui/ui'
import {
  DEFAULT_PASSPHRASE, DEFAULT_PASSWORD, LIMITS, passphrase, password, wordList, type PassphraseOptions, type PasswordOptions,
} from './bw/generate'
import { copy, Strength } from './parts'
import '../../ui/shared.css'

type Mode = 'password' | 'passphrase'

// The options last used stay for the tab (not stored: a generator's
// settings are no secret, but there is nothing to keep them for).
let lastMode: Mode = 'password'
let lastPw: PasswordOptions = DEFAULT_PASSWORD
let lastPp: PassphraseOptions = DEFAULT_PASSPHRASE

function useGenerator() {
  const [mode, setMode] = useState<Mode>(lastMode)
  const [pw, setPw] = useState(lastPw)
  const [pp, setPp] = useState(lastPp)
  const [words, setWords] = useState<string[] | null>(null)
  const [value, setValue] = useState('')
  const [n, setN] = useState(0)
  useEffect(() => {
    lastMode = mode
    lastPw = pw
    lastPp = pp
    if (mode === 'password') setValue(password(pw))
    else if (words) setValue(passphrase(pp, words))
    else void wordList().then(setWords)
  }, [mode, pw, pp, words, n])
  return { mode, setMode, pw, setPw, pp, setPp, value: mode === 'passphrase' && !words ? '' : value, again: () => setN((x) => x + 1) }
}

function GeneratorBody({ g }: { g: ReturnType<typeof useGenerator> }) {
  const { mode, pw, pp } = g
  const [typed, setTyped] = useState<string | null>(null)
  return (
    <div className="pw-gen">
      <div className="segmented" role="tablist" aria-label="Kind">
        <button type="button" role="tab" aria-selected={mode === 'password'} onClick={() => g.setMode('password')}>Password</button>
        <button type="button" role="tab" aria-selected={mode === 'passphrase'} onClick={() => g.setMode('passphrase')}>Passphrase</button>
      </div>
      <div className="pw-gen-out">
        <output className="mono" aria-label="Generated" aria-live="polite">{g.value}</output>
        <IconButton type="button" icon="refresh" label="Generate again" onClick={g.again} />
        <IconButton type="button" icon="copy" label="Copy" onClick={() => void copy(g.value, mode === 'password' ? 'Password' : 'Passphrase')} />
      </div>
      <Strength password={g.value} />
      {mode === 'password' ? (
        <div className="pw-gen-opts">
          <label className="pw-range">
            <span>Length</span>
            <input type="range" min={LIMITS.minLength} max={64} value={Math.min(64, pw.length)} onChange={(e) => g.setPw({ ...pw, length: Number(e.target.value) })} />
            {/* What is typed stands until it is a length: "2" on the way to
                "20" is not one. */}
            <input type="number" aria-label="Length" min={LIMITS.minLength} max={LIMITS.maxLength} value={typed ?? pw.length}
              onChange={(e) => {
                const length = Number(e.target.value)
                setTyped(e.target.value)
                if (Number.isInteger(length) && length >= LIMITS.minLength && length <= LIMITS.maxLength) g.setPw({ ...pw, length })
              }}
              onBlur={() => {
                const length = Math.min(LIMITS.maxLength, Math.max(LIMITS.minLength, Math.round(Number(typed)) || pw.length))
                setTyped(null)
                // Only when it changes: new options make a new password.
                if (length !== pw.length) g.setPw({ ...pw, length })
              }} />
          </label>
          <div className="pw-gen-checks">
            {([['upper', 'A-Z'], ['lower', 'a-z'], ['digits', '0-9'], ['special', '!@#$%^&*']] as const).map(([k, label]) => (
              <label key={k} className="check-row"><input type="checkbox" checked={pw[k]} onChange={(e) => g.setPw({ ...pw, [k]: e.target.checked })} />{label}</label>
            ))}
            <label className="check-row"><input type="checkbox" checked={pw.avoidAmbiguous} onChange={(e) => g.setPw({ ...pw, avoidAmbiguous: e.target.checked })} />Avoid look-alikes</label>
          </div>
          <div className="pw-gen-mins">
            <label className="pw-num"><span>Digits at least</span>
              <input type="number" min={0} max={9} value={pw.minDigits} disabled={!pw.digits} onChange={(e) => g.setPw({ ...pw, minDigits: Math.max(0, Math.min(9, Number(e.target.value) || 0)) })} /></label>
            <label className="pw-num"><span>Special at least</span>
              <input type="number" min={0} max={9} value={pw.minSpecial} disabled={!pw.special} onChange={(e) => g.setPw({ ...pw, minSpecial: Math.max(0, Math.min(9, Number(e.target.value) || 0)) })} /></label>
          </div>
        </div>
      ) : (
        <div className="pw-gen-opts">
          <label className="pw-range">
            <span>Words</span>
            <input type="range" min={LIMITS.minWords} max={LIMITS.maxWords} value={pp.words} onChange={(e) => g.setPp({ ...pp, words: Number(e.target.value) })} />
            <output>{pp.words}</output>
          </label>
          <label className="pw-num"><span>Separator</span>
            <input value={pp.separator} maxLength={1} onChange={(e) => g.setPp({ ...pp, separator: e.target.value })} /></label>
          <div className="pw-gen-checks">
            <label className="check-row"><input type="checkbox" checked={pp.capitalize} onChange={(e) => g.setPp({ ...pp, capitalize: e.target.checked })} />Capitalise</label>
            <label className="check-row"><input type="checkbox" checked={pp.includeNumber} onChange={(e) => g.setPp({ ...pp, includeNumber: e.target.checked })} />Include a number</label>
          </div>
        </div>
      )}
    </div>
  )
}

export function GeneratorPage() {
  const g = useGenerator()
  return (
    <Page title="Generator">
      <div className="pw-page"><GeneratorBody g={g} /></div>
    </Page>
  )
}

export function GeneratorDialog({ onClose, onUse }: { onClose: () => void; onUse: (value: string) => void }) {
  const g = useGenerator()
  return (
    <Dialog open title="Generator" onClose={onClose}>
      <GeneratorBody g={g} />
      <div className="actions">
        <Button type="button" onClick={onClose}>Cancel</Button>
        <Button type="button" kind="primary" disabled={!g.value} onClick={() => onUse(g.value)}>Use</Button>
      </div>
    </Dialog>
  )
}
