// Administration, Sign-in (docs/plans/organisations.md, O10a and section
// 16): the organisation's own identity provider, with Hearth as its
// OpenID Connect client or SAML service provider. The issuer and client
// (OpenID Connect) or the provider's metadata (SAML), the claims or
// attributes, who gets an account, and groups from the provider. The
// addresses (and, for SAML, Hearth's metadata) to give the provider are
// shown to copy. Nothing changes for anyone until it is switched on and
// saved. Kerberos sign-in (internal/kerbsignin) is its own section: the
// realm, Hearth's service principal and the keytab, with the keytab's
// keys as the server read them.
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { useRows } from '../../ui/find'
import { Copy, copyText } from '../../ui/copy'
import { ask, Badge, Button, ErrorText, Field, IconButton, Switch, toast, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import { GroupPicker } from './Admin'
import '../settings/settings.css'
import '../../ui/shared.css'
import './signinprovider.css'

type Settings = Schemas['ProviderSettings']
type Mapping = Schemas['GroupMapping']

// What a provider nobody has set up starts from: the standard claims and
// the scopes that let Hearth follow the provider (offline_access).
const suggested: Settings = {
  enabled: false, name: '', issuer: '', clientId: '', hasSecret: false, scopes: ['openid', 'profile', 'email', 'offline_access'],
  claimUsername: 'preferred_username', claimEmail: 'email', claimName: 'name', claimGroups: 'groups', accounts: 'invite',
  trustMfa: false, signoutProvider: false, groups: [], provider: 'oidc',
}

// Microsoft Entra ID's issuer for a tenant (v2.0 endpoints), and the
// tenant read back from one.
const entraIssuer = (tenant: string) => `https://login.microsoftonline.com/${tenant.trim()}/v2.0`
const tenantOf = (issuer: string) => issuer.match(/^https:\/\/login\.microsoftonline\.com\/([^/]+)\/v2\.0$/)?.[1] ?? ''

// The Entra preset (docs/plans/organisations.md, section 6): its claims,
// app roles for groups (a roles claim never overflows as groups can), and
// offline_access so Hearth follows the provider.
const entraPreset: Partial<Settings> = {
  provider: 'entra', name: 'Microsoft', claimUsername: 'preferred_username', claimEmail: 'email', claimName: 'name', claimGroups: 'roles',
}

// A SAML provider starts from the attributes' common friendly names
// (eduPerson and inetOrgPerson); AD FS and Entra name theirs by URI.
const samlPreset: Partial<Settings> = {
  provider: 'saml', claimUsername: 'uid', claimEmail: 'mail', claimName: 'displayName', claimGroups: 'groups',
}
// The OpenID Connect claims, for a switch back from SAML.
const oidcClaims: Partial<Settings> = {
  claimUsername: suggested.claimUsername, claimEmail: suggested.claimEmail, claimName: suggested.claimName, claimGroups: suggested.claimGroups,
}

export function SignInProvider() {
  const { data, error, reload } = useData(() => api<Schemas['SsoAdminOutputBody']>('GET', '/admin/sso'))
  useUsable(data !== null)
  if (!data) return <Waiting error={error} retry={reload} />
  return (
    <div className="stack">
      <Accounts />
      <ProviderForm data={data} reload={reload} />
      <Kerberos />
      <Provisioning />
    </div>
  )
}

// Accounts: who may get in without an admin (internal/signinways).
// Members' emailed sign-in codes (on unless switched off), and creating
// an account from the sign-in page: off, open, or after an admin's
// approval, from any address or only the domains named, joining the
// groups ticked. The switch, the choice and the groups save as they
// change, as Provisioning's switch below does; the domains have their
// own button.
function Accounts() {
  const { data, error, reload } = useData(() => api<Schemas['Ways']>('GET', '/admin/signin-settings'))
  const groups = useData(() => api<Schemas['GroupsOutputBody']>('GET', '/admin/groups'))
  const [domains, setDomains] = useState('')
  // The ticks show at once; the save follows (and the reload confirms).
  const [picked, setPicked] = useState<number[]>([])
  useEffect(() => {
    if (data) setPicked(data.signupGroupIds ?? [])
  }, [data])
  // Another setting saved leaves the domains being typed.
  const stored = data && (data.signupDomains ?? []).join(', ')
  useEffect(() => {
    if (stored !== null) setDomains(stored)
  }, [stored])
  // Each save sends all of them as last read: one at a time.
  const save = useAction(async (change: Partial<Schemas['Ways']>) => {
    await api('PUT', '/admin/signin-settings', { ...data, ...change })
    toast('Saved')
    await reload()
  })
  if (!data) return <Waiting error={error} retry={reload} />
  // The domains and groups are of both ways to an account.
  const joining = data.signup !== 'off' || data.guestsJoin
  return (
    <section className="stack" aria-label="Accounts">
      <h2 className="section-title">Accounts</h2>
      <div className="setting">
        <span className="setting-label">Emailed sign-in codes for members</span>
        <Switch label="Emailed sign-in codes for members" checked={data.emailCodes} disabled={save.busy} onChange={(emailCodes) => void save.run({ emailCodes })} />
      </div>
      <div className="field">
        <label htmlFor="signup-mode">Creating accounts</label>
        <select id="signup-mode" value={data.signup} disabled={save.busy} onChange={(e) => void save.run({ signup: e.target.value as Schemas['Ways']['signup'] })}>
          <option value="off">Off</option>
          <option value="open">Open</option>
          <option value="approval">Needs approval</option>
        </select>
      </div>
      <div className="setting">
        <span className="setting-label">Guests can get a full account</span>
        <Switch label="Guests can get a full account" checked={!!data.guestsJoin} disabled={save.busy} onChange={(guestsJoin) => void save.run({ guestsJoin })} />
      </div>
      {joining && (
        <form className="field-row" onSubmit={(e: FormEvent) => { e.preventDefault(); void save.run({ signupDomains: domains.split(/[\s,;]+/).filter(Boolean) }) }}>
          <Field label="Allowed email domains" className="grow" placeholder="Any" autoCapitalize="none" spellCheck={false} value={domains} onChange={(e) => setDomains(e.target.value)} />
          <Button type="submit" busy={save.busy}>Save domains</Button>
        </form>
      )}
      {joining && (groups.data?.groups ?? []).length > 0 && (
        <GroupPicker legend="Default groups" groups={groups.data!.groups} value={picked} disabled={save.busy}
          onChange={(signupGroupIds) => { setPicked(signupGroupIds); void save.run({ signupGroupIds }) }} />
      )}
      <ErrorText error={save.error} />
    </section>
  )
}

type KerberosSettings = Schemas['KerberosSettings']

// readBase64 is a chosen file's bytes in base64, as the save sends a
// keytab.
const readBase64 = (f: File) => new Promise<string>((done, fail) => {
  const r = new FileReader()
  r.onload = () => done(String(r.result).replace(/^data:[^,]*,/, ''))
  r.onerror = () => fail(r.error)
  r.readAsDataURL(f)
})

// Kerberos is Kerberos sign-in (internal/kerbsignin): on or off, the
// realm, the service principal, the keytab (kept sealed on the server;
// a new file replaces it), how a principal finds its account, what one
// without an account gets, whether a ticket counts as both factors and
// whether the sign-in page tries it by itself. Below the form, the
// keytab's keys as the server read them, or what is wrong with it.
function Kerberos() {
  const { data, error, reload } = useData(() => api<Schemas['KerberosAdminOutputBody']>('GET', '/admin/kerberos'))
  const [f, setF] = useState<KerberosSettings | null>(null)
  const [file, setFile] = useState<File | null>(null)
  const input = useRef<HTMLInputElement>(null)
  useEffect(() => {
    if (!data) return
    const st = data.settings
    // A realm not set yet suggests the service principal for this
    // address, as browsers will ask for it.
    setF({ ...st, spn: st.spn || (st.realm ? `HTTP/${location.hostname}@${st.realm}` : '') })
    setFile(null)
  }, [data])
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    if (!f) return
    const { hasKeytab: _h, updatedAt: _u, ...rest } = f
    await api('PUT', '/admin/kerberos', { ...rest, keytab: file ? await readBase64(file) : undefined })
    await reload()
    toast('Saved')
  })
  if (!data || !f) return <Waiting error={error} retry={reload} />
  const set = (patch: Partial<KerberosSettings>) => setF({ ...f, ...patch })
  const st = data.status
  return (
    <>
    <form className="stack" aria-label="Kerberos" onSubmit={(e) => void save.run(e)}>
      <h2 className="section-title">Kerberos</h2>
      <div className="setting">
        <span className="setting-label"><strong>Kerberos sign-in</strong></span>
        <Switch label="Kerberos sign-in" checked={f.enabled} onChange={(enabled) => set({ enabled })} />
      </div>
      {data.settings.hasKeytab && (
        <div className="sso-status">
          <Badge tone={data.settings.enabled ? 'ok' : 'neutral'}>{data.settings.enabled ? 'On' : 'Off'}</Badge>
          <Badge tone={st.loads && st.holdsSpn ? 'ok' : 'warn'}>{st.loads && st.holdsSpn ? 'Keytab loads' : st.problem ?? 'Keytab does not load'}</Badge>
        </div>
      )}
      <div className="field-pair">
        <Field label="Realm" maxLength={255} autoCapitalize="characters" spellCheck={false} className="grow" placeholder="CORP.EXAMPLE.ORG"
          value={f.realm} onChange={(e) => set({ realm: e.target.value })} />
        <Field label="Service principal" maxLength={512} autoCapitalize="none" spellCheck={false} className="grow"
          placeholder={`HTTP/${location.hostname}@${f.realm || 'REALM'}`} value={f.spn} onChange={(e) => set({ spn: e.target.value })} />
      </div>
      <div className="setting">
        <span className="setting-label">Keytab</span>
        <span className="krb-file">
          {(file || data.settings.hasKeytab) && <span className="field-value">{file ? file.name : 'Saved'}</span>}
          <Button kind="secondary" icon="upload" onClick={() => input.current?.click()}>{file || data.settings.hasKeytab ? 'Replace' : 'Choose file'}</Button>
        </span>
        <input ref={input} type="file" accept=".keytab,application/octet-stream" hidden aria-label="Keytab file"
          onChange={(e) => { setFile(e.target.files?.[0] ?? null); e.target.value = '' }} />
      </div>
      {st.keys.length > 0 && (
        <ul className="krb-keys" aria-label="Keytab keys">
          {st.keys.map((k, i) => (
            <li key={i}><span className="field-value">{k.principal}</span><span className="muted">{`kvno ${k.kvno} · ${k.encType}`}</span></li>
          ))}
        </ul>
      )}
      <div className="field">
        <label htmlFor="krb-mapping">Account</label>
        <select id="krb-mapping" value={f.mapping} onChange={(e) => {
          const mapping = e.target.value as KerberosSettings['mapping']
          set({ mapping, unknown: mapping === 'email' ? 'refuse' : f.unknown })
        }}>
          <option value="username">Username</option>
          <option value="email">Email address at the mail domain</option>
        </select>
      </div>
      {f.mapping === 'email' && (
        <Field label="Mail domain" maxLength={253} autoCapitalize="none" spellCheck={false} placeholder="corp.example" required
          value={f.mailDomain ?? ''} onChange={(e) => set({ mailDomain: e.target.value })} />
      )}
      <div className="field">
        <label htmlFor="krb-unknown">No account</label>
        <select id="krb-unknown" value={f.unknown} disabled={f.mapping === 'email'} onChange={(e) => set({ unknown: e.target.value as KerberosSettings['unknown'] })}>
          <option value="refuse">Refuse</option>
          <option value="create">Make an account when creating accounts is Open</option>
        </select>
      </div>
      <div className="setting">
        <span className="setting-label">Counts as two-factor</span>
        <Switch label="Counts as two-factor" checked={f.strong} onChange={(strong) => set({ strong })} />
      </div>
      <div className="setting">
        <span className="setting-label">Try it when the sign-in page opens</span>
        <Switch label="Try it when the sign-in page opens" checked={f.silent} onChange={(silent) => set({ silent })} />
      </div>
      <ErrorText error={save.error} />
      <div className="actions"><Button kind="primary" type="submit" busy={save.busy}>Save</Button></div>
    </form>
    {data.settings.enabled && <KerberosLinks realm={data.settings.realm} />}
    </>
  )
}

// KerberosLinks lists the accounts bound to Kerberos principals and links
// one more: an account Kerberos did not make is reached by a ticket only
// through its link (people can also link their own in Settings).
function KerberosLinks({ realm }: { realm: string }) {
  const { data, error, reload } = useData(() => api<Schemas['KerberosLinksOutputBody']>('GET', '/admin/kerberos/links'))
  const [username, setUsername] = useState('')
  const [principal, setPrincipal] = useState('')
  const act = useAction(async (fn: () => Promise<unknown>) => { await fn(); await reload() })
  const pages = useRows(data?.links, (l) => `${l.username} ${l.principal}`, 'Search linked accounts')
  if (!data) return <Waiting error={error} retry={reload} />
  const add = () => act.run(async () => {
    await api('PUT', '/admin/kerberos/links', { username: username.trim(), principal: principal.trim() })
    setUsername('')
    setPrincipal('')
  })
  const remove = (l: Schemas['KerberosLink']) => act.run(async () => {
    if (await ask(`Unlink ${l.username} from ${l.principal}?`, 'Unlink')) await api('DELETE', `/admin/kerberos/links/${l.userId}`)
  })
  return (
    <form className="stack" aria-label="Linked accounts" onSubmit={(e) => { e.preventDefault(); void add() }}>
      <h3 className="krb-links-title">Linked accounts</h3>
      {pages.find}
      {data.links.length > 0 && (
        <ul className="krb-keys krb-links" aria-label="Linked principals">
          {pages.rows.map((l) => (
            <li key={l.userId}><span className="field-value">{l.username}</span><span className="muted">{l.principal}</span>
              <IconButton icon="trash" label={`Unlink ${l.username}`} onClick={() => void remove(l)} /></li>
          ))}
        </ul>
      )}
      {pages.pager}
      <div className="field-pair">
        <Field label="Username" maxLength={254} autoCapitalize="none" spellCheck={false} className="grow" value={username} onChange={(e) => setUsername(e.target.value)} />
        <Field label="Principal" maxLength={512} autoCapitalize="none" spellCheck={false} className="grow" placeholder={`name@${realm || 'REALM'}`}
          value={principal} onChange={(e) => setPrincipal(e.target.value)} />
      </div>
      <ErrorText error={act.error} />
      <div className="actions"><Button type="submit" busy={act.busy} disabled={!username.trim() || !principal.trim()}>Link</Button></div>
    </form>
  )
}

// Provisioning (docs/plans/organisations.md, O10): the directory pushes
// accounts and groups by SCIM 2.0 with its own token, shown once.
function Provisioning() {
  const { data, error, reload } = useData(() => api<Schemas['ScimAdminOutputBody']>('GET', '/admin/scim'))
  const [token, setToken] = useState('')
  const act = useAction(async (fn: () => Promise<void>) => { await fn(); await reload() })
  if (!data) return <Waiting error={error} retry={reload} />
  return (
    <section className="stack" aria-label="Provisioning">
      <h2 className="section-title">Provisioning (SCIM)</h2>
      <div className="setting">
        <span className="setting-label">Accounts and groups from the directory</span>
        <Switch label="Accounts and groups from the directory" checked={data.enabled}
          onChange={(enabled) => void act.run(() => api('PUT', '/admin/scim', { enabled }))} />
      </div>
      <div className="field"><span className="field-name">SCIM address</span><Copy value={data.url} label="SCIM address" /></div>
      {token ? <div className="field"><span className="field-name">Token</span><Copy value={token} label="Token" /></div> : (
        <div className="actions">
          <Button onClick={() => void act.run(async () => {
            if (data.hasToken && !(await ask('Make a new token? The directory\'s current one stops working.', 'New token'))) return
            setToken((await api<Schemas['ScimTokenOutputBody']>('POST', '/admin/scim/token')).token)
          })}>{data.hasToken ? 'New token' : 'Make a token'}</Button>
        </div>
      )}
      <ErrorText error={act.error} />
    </section>
  )
}

// ServiceProvider is what a SAML provider is given: Hearth's metadata
// (its address, or the document to upload), the entity ID and the two
// addresses for providers that are set up by hand.
function ServiceProvider({ sp }: { sp: Schemas['SPInfo'] }) {
  const [done, setDone] = useState(false)
  return (
    <fieldset className="sso-claims" aria-label="Service provider">
      <legend>Service provider</legend>
      <div className="field"><span className="field-name">Metadata URL</span><Copy value={sp.metadataUrl} label="Service provider metadata URL" /></div>
      <div className="field"><span className="field-name">Entity ID</span><Copy value={sp.entityId} label="Service provider entity ID" /></div>
      <div className="field"><span className="field-name">Assertion consumer service</span><Copy value={sp.acs} label="Assertion consumer service" /></div>
      <div className="field"><span className="field-name">Single logout</span><Copy value={sp.slo} label="Single logout" /></div>
      <div><Button icon={done ? 'check' : 'copy'} type="button" onClick={async () => {
        if (!(await copyText(sp.metadata))) return
        setDone(true)
        setTimeout(() => setDone(false), 1500)
      }}>{done ? 'Copied' : 'Copy metadata'}</Button></div>
    </fieldset>
  )
}

function ProviderForm({ data, reload }: { data: Schemas['SsoAdminOutputBody']; reload: () => Promise<void> }) {
  // The fields OpenID Connect needs are left out of a SAML provider's.
  const saved: Settings = data.settings.issuer
    ? { ...data.settings, issuer: data.settings.issuer ?? '', clientId: data.settings.clientId ?? '', scopes: data.settings.scopes ?? [] }
    : suggested
  const [f, setF] = useState<Settings>(saved)
  const [scopes, setScopes] = useState((saved.scopes ?? []).join(' '))
  const [secret, setSecret] = useState('')
  useEffect(() => {
    setF(saved)
    setScopes((saved.scopes ?? []).join(' '))
    setSecret('')
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [data])
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    const { hasSecret: _h, updatedAt: _u, ...rest } = f
    const samlOnly = f.provider === 'saml'
      ? { metadataUrl: f.metadataUrl?.trim() ?? '', metadata: f.metadataUrl?.trim() ? '' : f.metadata ?? '', issuer: '', clientId: '' }
      : { metadataUrl: '', metadata: '', trustEmail: false, encrypted: false, idpInitiated: false }
    await api('PUT', '/admin/sso', {
      ...rest, ...samlOnly, scopes: f.provider === 'saml' ? [] : scopes.split(/\s+/).filter(Boolean), clientSecret: secret || undefined,
      groups: f.groups.filter((m) => m.value.trim() && m.groupId).map(({ value, groupId }) => ({ value, groupId })),
    })
    await reload()
    toast('Saved')
  })
  const set = (patch: Partial<Settings>) => setF({ ...f, ...patch })
  const setMap = (i: number, patch: Partial<Mapping>) => set({ groups: f.groups.map((m, j) => (j === i ? { ...m, ...patch } : m)) })
  const groups = data.groups ?? []
  const st = data.status
  const saml = f.provider === 'saml'
  return (
    <form className="stack" aria-label="Identity provider" onSubmit={(e) => void save.run(e)}>
      <div className="setting">
        <span className="setting-label"><strong>Sign-in through your organisation</strong></span>
        <Switch label="Sign-in through your organisation" checked={f.enabled} onChange={(enabled) => set({ enabled })} />
      </div>
      {data.settings.issuer && (
        <div className="sso-status">
          <Badge tone={data.settings.enabled ? 'ok' : 'neutral'}>{data.settings.enabled ? 'On' : 'Off'}</Badge>
          <span className="muted">{`${st.links} linked · ${st.checked} followed · ${st.disabled} disabled by the provider`}</span>
        </div>
      )}
      <div className="field">
        <label htmlFor="sso-provider">Provider</label>
        <select id="sso-provider" value={f.provider} onChange={(e) => {
          const was = f.provider
          if (e.target.value === 'entra') {
            set({ ...entraPreset, issuer: entraIssuer(tenantOf(was === 'saml' ? '' : f.issuer ?? '')) })
            setScopes('openid profile email offline_access')
          } else if (e.target.value === 'saml') set(samlPreset)
          else set({ provider: 'oidc', ...(was === 'saml' ? { ...oidcClaims, issuer: '' } : {}) })
        }}>
          <option value="oidc">OpenID Connect</option>
          <option value="entra">Microsoft Entra ID</option>
          <option value="saml">SAML 2.0</option>
        </select>
      </div>
      <Field label="Button name" required maxLength={64} placeholder="Hospital" value={f.name} onChange={(e) => set({ name: e.target.value })} />
      {saml ? (
        <>
          <Field label="Metadata URL" type="url" maxLength={2048} autoCapitalize="none" spellCheck={false} placeholder="https://id.example.org/saml/metadata"
            value={f.metadataUrl ?? ''} onChange={(e) => set({ metadataUrl: e.target.value })} />
          {!f.metadataUrl && (
            <div className="field">
              <label htmlFor="sso-metadata">Metadata</label>
              <textarea id="sso-metadata" rows={4} spellCheck={false} maxLength={1048576} value={f.metadata ?? ''}
                onChange={(e) => set({ metadata: e.target.value })} />
            </div>
          )}
          {data.settings.provider === 'saml' && data.settings.issuer && (
            <div className="field"><span className="field-name">Entity ID</span><span className="field-value">{data.settings.issuer}</span></div>
          )}
        </>
      ) : (
        <>
          {f.provider === 'entra' ? (
            <Field label="Tenant ID" required maxLength={64} autoCapitalize="none" spellCheck={false} placeholder="00000000-0000-0000-0000-000000000000"
              value={tenantOf(f.issuer ?? '')} onChange={(e) => set({ issuer: entraIssuer(e.target.value) })} />
          ) : (
            <Field label="Issuer" type="url" required maxLength={512} autoCapitalize="none" spellCheck={false} placeholder="https://id.example.org"
              value={f.issuer} onChange={(e) => set({ issuer: e.target.value })} />
          )}
          <div className="field-pair">
            <Field label="Client ID" required maxLength={256} autoCapitalize="none" spellCheck={false} className="grow" value={f.clientId}
              onChange={(e) => set({ clientId: e.target.value })} />
            <Field label="Client secret" type="password" autoComplete="new-password" maxLength={1024} className="grow"
              placeholder={data.settings.hasSecret ? 'Saved' : ''} value={secret} onChange={(e) => setSecret(e.target.value)} />
          </div>
          <Field label="Scopes" required maxLength={512} autoCapitalize="none" spellCheck={false} value={scopes} onChange={(e) => setScopes(e.target.value)} />
        </>
      )}
      <fieldset className="sso-claims">
        <legend>{saml ? 'Attributes' : 'Claims'}</legend>
        <div className="field-pair">
          <Field label="Username" required maxLength={128} className="grow" value={f.claimUsername} onChange={(e) => set({ claimUsername: e.target.value })} />
          <Field label="Email" required maxLength={128} className="grow" value={f.claimEmail} onChange={(e) => set({ claimEmail: e.target.value })} />
        </div>
        <div className="field-pair">
          <Field label="Name" required maxLength={128} className="grow" value={f.claimName} onChange={(e) => set({ claimName: e.target.value })} />
          <Field label="Groups" maxLength={128} className="grow" value={f.claimGroups} onChange={(e) => set({ claimGroups: e.target.value })} />
        </div>
      </fieldset>
      <div className="field">
        <label htmlFor="sso-accounts">New people</label>
        <select id="sso-accounts" value={f.accounts} onChange={(e) => set({ accounts: e.target.value as Settings['accounts'] })}>
          <option value="invite">Invited people only</option>
          <option value="create">An account at first sign-in</option>
        </select>
      </div>
      {saml && (
        <>
          <div className="setting">
            <span className="setting-label">The provider verifies addresses</span>
            <Switch label="The provider verifies addresses" checked={!!f.trustEmail} onChange={(trustEmail) => set({ trustEmail })} />
          </div>
          <div className="setting">
            <span className="setting-label">Encrypted assertions only</span>
            <Switch label="Encrypted assertions only" checked={!!f.encrypted} onChange={(encrypted) => set({ encrypted })} />
          </div>
          <div className="setting">
            <span className="setting-label">Sign-in started at the provider</span>
            <Switch label="Sign-in started at the provider" checked={!!f.idpInitiated} onChange={(idpInitiated) => set({ idpInitiated })} />
          </div>
        </>
      )}
      <div className="setting">
        <span className="setting-label">Count the provider's two-factor</span>
        <Switch label="Count the provider's two-factor" checked={f.trustMfa} onChange={(trustMfa) => set({ trustMfa })} />
      </div>
      <div className="setting">
        <span className="setting-label">Sign out at the provider too</span>
        <Switch label="Sign out at the provider too" checked={f.signoutProvider} onChange={(signoutProvider) => set({ signoutProvider })} />
      </div>
      <fieldset className="sso-groups">
        <legend>Groups from the provider</legend>
        {f.groups.map((m, i) => (
          <div className="field-row sso-map" key={i}>
            <Field label={saml ? 'Attribute value' : 'Claim value'} required maxLength={256} className="grow" value={m.value} onChange={(e) => setMap(i, { value: e.target.value })} />
            <div className="field grow">
              <label htmlFor={`sso-map-${i}`}>Group</label>
              <select id={`sso-map-${i}`} required value={m.groupId || ''} onChange={(e) => setMap(i, { groupId: Number(e.target.value) })}>
                <option value="" disabled>Choose</option>
                {groups.map((g) => <option key={g.id} value={g.id}>{g.name}</option>)}
              </select>
            </div>
            <IconButton icon="trash" label={`Remove ${m.value || 'mapping'}`} onClick={() => set({ groups: f.groups.filter((_, j) => j !== i) })} />
          </div>
        ))}
        <div><Button icon="plus" type="button" disabled={groups.length === 0} onClick={() => set({ groups: [...f.groups, { value: '', groupId: 0 }] })}>Add mapping</Button></div>
      </fieldset>
      {saml ? <ServiceProvider sp={data.sp} /> : (
        <>
          <div className="field"><span className="field-name">Redirect URI</span><Copy value={data.redirectUri} label="Redirect URI" /></div>
          {f.provider === 'entra'
            ? <div className="field"><span className="field-name">Front-channel logout URL</span><Copy value={data.frontchannelUri} label="Front-channel logout URL" /></div>
            : <div className="field"><span className="field-name">Back-channel logout URI</span><Copy value={data.logoutUri} label="Back-channel logout URI" /></div>}
        </>
      )}
      <ErrorText error={save.error} />
      <div className="actions"><Button kind="primary" type="submit" busy={save.busy}>Save</Button></div>
    </form>
  )
}
