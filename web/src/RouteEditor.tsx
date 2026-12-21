import { JobStatus, type JobAccepted } from './ContainerActions'
import { useState, type FormEvent } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from './api'
import { LoadError } from './display'

type PathRule = { prefix: string; stripPrefix?: boolean; upstream?: string; port?: number; redirect?: string }
export type Route = {
  paths?: PathRule[]; redirect?: string; compression?: string; headerPolicy?: string; probePath?: string
  id?: string; owner?: string; domain: string; aliases?: string[]; containerId?: string; upstream?: string
  port: number; enabled: boolean; tls?: string
}
type Proposal = { action: string; route: Route; existing?: string }
type Preview = { route: Route; confirmation: string; changes: { path: string; kind: string; detail: string; source?: string; before?: string }[] }
const blank: Route = { domain: '', enabled: true, port: 8080, tls: 'auto' }

export function RouteEditor({ csrf, observed, applyConfigured }: { csrf: string; applyConfigured: boolean; observed: { addresses: string[]; extractable: boolean; source: string }[] }) {
  const client = useQueryClient()
  const [proposal, setProposal] = useState<Proposal>()
  const [job, setJob] = useState('')
  const [pending, setPending] = useState(false)
  const [key, setKey] = useState(() => crypto.randomUUID())
  const managed = useQuery({ queryKey: ['proxy-managed'], queryFn: ({ signal }) => api<{items: Route[]}>('/proxy/managed', { signal }) })
  const containers = useQuery({ queryKey: ['proxy-containers'], queryFn: ({ signal }) => api<{items: {id: string; name: string; state: string}[]}>('/containers?limit=200', { signal }) })
  const [draft, setDraft] = useState<Route>()
  const [paths, setPaths] = useState<PathRule[]>([])
  const [advanced, setAdvanced] = useState(false)
  const [preview, setPreview] = useState<Preview>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  async function review(proposal: Proposal) {
    setError('')
    setBusy(true)
    setPreview(undefined)
    setProposal(proposal)
    setKey(crypto.randomUUID())
    try {
      setPreview(await api<Preview>('/proxy/preview', { method: 'POST', headers: { 'X-CSRF-Token': csrf }, body: JSON.stringify(proposal) }))
    } catch (failure) { setError(errorMessage(failure)) } finally { setBusy(false) }
  }
  async function apply() {
    if (!preview || !proposal) return
    setBusy(true)
    setError('')
    try {
      const queued = await api<JobAccepted>('/proxy/apply', {
        method: 'POST', headers: { 'X-CSRF-Token': csrf, 'Idempotency-Key': key },
        body: JSON.stringify({ ...proposal, confirmation: preview.confirmation }),
      })
      setJob(queued.jobId)
      setPending(true)
      setPreview(undefined)
    } catch (failure) { setError(errorMessage(failure)) } finally { setBusy(false) }
  }
  function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    const f = new FormData(e.currentTarget)
    const value = (key: string) => String(f.get(key) ?? '').trim()
    void review({ action: 'save', route: {
      paths, redirect: value('redirect'), compression: value('compression'), headerPolicy: value('headers'), probePath: value('probe'),
      id: draft?.id, domain: value('domain'), aliases: value('aliases').split(/[ ,]+/).filter(Boolean), enabled: f.has('enabled'),
      containerId: value('container'), upstream: value('upstream'), port: value('redirect') ? 0 : Number(f.get('port')), tls: value('tls'),
    } })
  }
  return <section className="panel activity">
    <h2>Managed routes</h2>
    {managed.isPending && <p role="status">Loading managed routes…</p>}
    {managed.isError && <LoadError error={managed.error} retry={() => void managed.refetch()} />}
    {managed.data?.items.length === 0 && <p>No managed routes yet.</p>}
    <ul>{managed.data?.items.map(route => <li key={route.id}>{route.domain} · {route.enabled ? 'Enabled' : 'Disabled'}
      {route.owner ? <p>Managed by an application deployment.</p> : <div className="controls"><button onClick={() => { setDraft(route); setPaths(route.paths ?? []); setPreview(undefined) }}>Edit {route.domain}</button>
        <button disabled={busy} onClick={() => void review({ action: 'delete', route })}>Preview deletion</button></div>}
    </li>)}</ul>
    <div className="controls"><button onClick={() => { setDraft({ ...blank }); setPaths([]); setPreview(undefined) }}>New route</button></div>
    {observed.filter(route => route.extractable && !route.source.startsWith('sites-enabled/infralite-')).map(route =>
      <button key={route.addresses[0]} disabled={busy} onClick={() => void review({ action: 'extract', existing: route.addresses[0], route: blank })}>Preview extraction of {route.addresses[0]}</button>)}
    {draft && <form className="settings-form" key={draft.id ?? 'new'} onChange={() => setPreview(undefined)} onSubmit={submit}>
      <label>Domain<input name="domain" defaultValue={draft.domain} required /></label>
      <label>Aliases<input name="aliases" defaultValue={draft.aliases?.join(', ')} /></label>
      <label>Destination container<select name="container" defaultValue={draft.containerId ?? ''}>
        <option value="">Use an approved upstream</option>
        {containers.data?.items.filter(item => item.state === 'running').map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
      </select></label>
      <label>Approved upstream host<input name="upstream" defaultValue={draft.upstream} /></label>
      <label>Internal port<input name="port" type="number" min="1" max="65535" defaultValue={draft.port} required /></label>
      <label>HTTPS<select name="tls" defaultValue={draft.tls ?? 'auto'}><option value="auto">Automatic HTTPS</option><option value="internal">Internal CA</option><option value="http">HTTP only</option></select></label>
      <label>Default redirect URL or path<input name="redirect" defaultValue={draft.redirect} /></label>
      <label>Compression<select name="compression" defaultValue={draft.compression ?? ''}><option value="">None</option><option value="both">Zstandard and gzip</option><option value="gzip">gzip</option><option value="zstd">Zstandard</option></select></label>
      <label>Response headers<select name="headers" defaultValue={draft.headerPolicy ?? ''}><option value="">Upstream defaults</option><option value="security">Security headers</option></select></label>
      <label>Probe path<input name="probe" defaultValue={draft.probePath ?? '/'} /></label>
      {paths.map((rule, i) => <fieldset key={i}>
        <legend>Path rule {i + 1}</legend>
        <label>Path prefix<input value={rule.prefix} onChange={e => setPaths(paths.map((p, n) => n === i ? { ...p, prefix: e.target.value } : p))} required /></label>
        <label><input type="checkbox" checked={rule.stripPrefix ?? false} onChange={e => setPaths(paths.map((p, n) => n === i ? { ...p, stripPrefix: e.target.checked } : p))} /> Strip matched prefix</label>
        <label>Override upstream<input value={rule.upstream ?? ''} onChange={e => setPaths(paths.map((p, n) => n === i ? { ...p, upstream: e.target.value } : p))} /></label>
        <label>Override port<input type="number" min="1" max="65535" value={rule.port ?? ''} onChange={e => setPaths(paths.map((p, n) => n === i ? { ...p, port: Number(e.target.value) } : p))} /></label>
        <label>Path redirect<input value={rule.redirect ?? ''} onChange={e => setPaths(paths.map((p, n) => n === i ? { ...p, redirect: e.target.value } : p))} /></label>
        <button type="button" onClick={() => { setPaths(paths.filter((_, n) => n !== i)); setPreview(undefined) }}>Remove path</button>
      </fieldset>)}
      <button type="button" onClick={() => { setPaths([...paths, { prefix: '' }]); setPreview(undefined) }}>Add path rule</button>
      <label><input name="enabled" type="checkbox" defaultChecked={draft.enabled} /> Enabled</label>
      <div className="controls"><button disabled={busy}>Preview route</button><button type="button" onClick={() => { setDraft(undefined); setPreview(undefined) }}>Close editor</button></div>
    </form>}
    <button onClick={() => setAdvanced(!advanced)}>Advanced route input</button>
    {advanced && <form className="settings-form" onSubmit={event => {
      event.preventDefault()
      try {
        const route = JSON.parse(String(new FormData(event.currentTarget).get('route'))) as Route
        void review({ action: 'save', route })
      } catch { setError('Enter a valid route JSON object.') }
    }}>
      <label>Route JSON<textarea name="route" rows={8} defaultValue={JSON.stringify(draft ?? blank, null, 2)} required /></label>
      <button disabled={busy}>Preview advanced route</button>
    </form>}
    {error && <p role="alert">{error}</p>}
    {preview && <section aria-label="Route change preview">
      <h3>Preview for {preview.route.domain}</h3>
      {preview.changes.map(change => <section key={change.path}><p><code>{change.path}</code> · {change.detail}</p>{change.before && <><h4>Current managed source</h4><pre>{change.before}</pre></>}{change.source && <><h4>Candidate source</h4><pre>{change.source}</pre></>}</section>)}
      {applyConfigured ? <button disabled={busy || pending} onClick={() => void apply()}>Apply confirmed changes</button>
        : <p>Configure a local probe origin to enable apply.</p>}
    </section>}
    {job && <JobStatus id={job} invalidate={() => {
      setPending(false)
      void client.invalidateQueries({ queryKey: ['proxy'] })
      void client.invalidateQueries({ queryKey: ['proxy-managed'] })
      void client.invalidateQueries({ queryKey: ['proxy-revisions'] })
    }} />}
  </section>
}
