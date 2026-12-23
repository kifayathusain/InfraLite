import {Issues} from './Issues'
import {SettingsPage} from './Settings'
import { JobsPage } from './Jobs'
import { SecurityPage } from './Security'
import { BackupsPage } from './Backups'
import { ProxyPage } from './Proxy'
import { PostgresPage } from './Postgres'
import { ComposePage } from './Compose'
import { ApplicationsPage } from './Applications'
import { Registries } from './Registries'
import { HousekeepingPage, ResourceDetail } from './Housekeeping'
import { EnvironmentIndicator, Overview } from './Overview'
import { Detail, Inventory } from './Inventory'
import { inventoryPages } from './resources'
import { type FormEvent, useRef, useCallback, useEffect, useState } from 'react'
import { api, ApiError, errorMessage, type Session } from './api'

function Access({ setup, onSession }: { setup: boolean; onSession: (session: Session) => void }) {
  const [creating, setCreating] = useState(setup)
  const [factorRequired, setFactorRequired] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = event.currentTarget
    const fields = new FormData(form)
    const credentials = { username: fields.get('username'), password: fields.get('password') }
    setBusy(true)
    setError('')
    try {
      if (creating) {
        await api('/setup', { method: 'POST', body: JSON.stringify({ ...credentials, bootstrapToken: String(fields.get('bootstrap')).trim() }) })
        setCreating(false)
      }
      const session = await api<Session>('/session', { method: 'POST', body: JSON.stringify({ ...credentials, code: String(fields.get('code') ?? '') }) })
      form.reset()
      onSession(session)
    } catch (failure) {
      if (failure instanceof ApiError && failure.code === 'factor_required') setFactorRequired(true)
      const passwordInput = form.elements.namedItem('password'); if (passwordInput instanceof HTMLInputElement) passwordInput.value = ''
      const codeInput = form.elements.namedItem('code'); if (codeInput instanceof HTMLInputElement) codeInput.value = ''
      setError(errorMessage(failure))
    } finally {
      setBusy(false)
    }
  }
  return <>
    <h1>{creating ? 'Set up administrator' : 'Sign in'}</h1>
    <form className="panel access" onSubmit={submit}>
      {creating && <label>Bootstrap token<input name="bootstrap" type="password" autoComplete="off" required /></label>}
      <label>Username<input name="username" autoComplete="username" minLength={3} maxLength={64} required /></label>
      <label>Password<input name="password" type="password" autoComplete={creating ? 'new-password' : 'current-password'} minLength={creating ? 12 : undefined} maxLength={256} required /></label>
      {factorRequired && !creating && <label>Authenticator or recovery code<input name="code" autoComplete="one-time-code" required /></label>}
      {error && <p role="alert">{error}</p>}
      <button disabled={busy}>{busy ? 'Please wait…' : creating ? 'Create administrator' : 'Sign in'}</button>
    </form>
  </>
}

export function App() {
  const drawer=useRef<HTMLDialogElement>(null)
  const trigger=useRef<HTMLButtonElement>(null)
  const [collapsed,collapse]=useState(false)
  const [session, setSession] = useState<Session>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const refresh = useCallback(async (signal?: AbortSignal) => {
    setError('')
    try { setSession(await api<Session>('/session', { signal })) }
    catch (failure) { if (!signal?.aborted) setError(errorMessage(failure)) }
  }, [])
  useEffect(() => {
    const controller = new AbortController()
    const ended = () => setSession({ authenticated: false, setupRequired: false })
    window.addEventListener('infralite-session-ended', ended)
    void refresh(controller.signal)
    return () => {
      controller.abort()
      window.removeEventListener('infralite-session-ended', ended)
    }
  }, [refresh])
  async function logout() {
    setBusy(true)
    setError('')
    try {
      await api('/session', { method: 'DELETE', headers: { 'X-CSRF-Token': session?.csrfToken ?? '' } })
      setSession({ authenticated: false, setupRequired: false })
    } catch (failure) { setError(errorMessage(failure)) }
    finally { setBusy(false) }
  }
  const [, page, id] = window.location.pathname.split('/')
  const housekeeping = page === 'housekeeping'
  const kind = inventoryPages.find(p => p[0] === page)?.[0]
  const navigation=<nav aria-label="Main">
        <small>Dashboard</small><a href="/" aria-current={page!=='issues' && page!=='settings' && !kind && !housekeeping && page !== 'registries' && page !== 'apps' && page !== 'projects' && page !== 'proxy' && page !== 'instances' && page !== 'backups' && page !== 'security' && page !== 'jobs' ? 'page' : undefined}>Overview</a>
        <small>Docker</small>{inventoryPages.map(([key, title]) => <a key={key} href={'/' + key} aria-current={kind === key ? 'page' : undefined}>{title}</a>)}
        <a href="/housekeeping" aria-current={housekeeping ? 'page' : undefined}>Housekeeping</a>
        <small>Deployments</small>
        <a href="/apps" aria-current={page === 'apps' ? 'page' : undefined}>Applications</a>
        <a href="/projects" aria-current={page === 'projects' ? 'page' : undefined}>Compose</a>
        <a href="/registries" aria-current={page === 'registries' ? 'page' : undefined}>Registries</a>
        <small>Reverse proxy</small>
        <a href="/proxy" aria-current={page === 'proxy' ? 'page' : undefined}>Caddy</a>
        <small>Databases & backups</small>
        <a href="/instances" aria-current={page === 'instances' ? 'page' : undefined}>PostgreSQL</a>
        <a href="/backups" aria-current={page === 'backups' ? 'page' : undefined}>Backups</a>
        <small>System</small><a href="/issues" aria-current={page==='issues'?'page':undefined}>Health issues</a>
        <a href="/jobs" aria-current={page === 'jobs' ? 'page' : undefined}>Jobs</a>
        <small>Settings</small><a href="/settings" aria-current={page==='settings'?'page':undefined}>Integrations</a><a href="/security" aria-current={page === 'security' ? 'page' : undefined}>Security</a>
        <button className="nav-button" disabled={busy} onClick={() => void logout()}>Sign out</button>
      </nav>
  return <div className={collapsed?'layout collapsed':'layout'}>
    <a className="skip-link" href="#content">Skip to content</a>
    <header><a className="brand" href="/">InfraLite</a>
      {session?.authenticated && <><button className="desktop" aria-expanded={!collapsed} onClick={()=>collapse(!collapsed)}>{collapsed?"Expand":"Collapse"}</button><button className="mobile" ref={trigger} onClick={()=>drawer.current?.showModal()}>Menu</button><div className="desktop">{navigation}</div><dialog ref={drawer} aria-label="Navigation" onClose={()=>trigger.current?.focus()}><button onClick={()=>drawer.current?.close()}>Close menu</button>{navigation}</dialog></>}
    </header>
    <main id="content" tabIndex={-1}>
      {session?.authenticated && <EnvironmentIndicator />}
      {error && <p role="alert">{error} <button onClick={() => void refresh()}>Retry</button></p>}
      {!session && !error && <p role="status">Loading session…</p>}
      {session?.authenticated && (kind === 'containers' && id ? <Detail id={id} csrf={session.csrfToken ?? ''} />
        : kind && kind !== 'containers' && id ? <ResourceDetail kind={kind} id={decodeURIComponent(id)} csrf={session.csrfToken ?? ''} />
        : page==='issues'?<Issues csrf={session.csrfToken??''}/> : page==='settings'?<SettingsPage/> : kind ? <Inventory kind={kind} csrf={session.csrfToken ?? ''} /> : housekeeping ? <HousekeepingPage /> : page === 'registries' ? <Registries csrf={session.csrfToken ?? ''} /> : page === 'apps' ? <ApplicationsPage csrf={session.csrfToken ?? ''} id={id} /> : page === 'projects' ? <ComposePage csrf={session.csrfToken ?? ''} id={id} /> : page === 'proxy' ? <ProxyPage csrf={session.csrfToken ?? ''} /> : page === 'jobs' ? <JobsPage csrf={session.csrfToken ?? ''} /> : page === 'security' ? <SecurityPage csrf={session.csrfToken ?? ''} /> : page === 'backups' ? <BackupsPage csrf={session.csrfToken ?? ''} /> : page === 'instances' ? <PostgresPage csrf={session.csrfToken ?? ''} id={id} /> : <Overview />)}
      {session && !session.authenticated && <Access key={String(session.setupRequired)} setup={session.setupRequired} onSession={setSession} />}
    </main>
  </div>
}





