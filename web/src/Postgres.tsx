import { useState, type FormEvent } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from './api'
import { LoadError } from './display'
import { JobStatus, type JobAccepted } from './ContainerActions'
import { PostgresDatabases } from './PostgresDatabases'
import { PostgresRoles } from './PostgresRoles'
import { PostgresConnections } from './PostgresConnections'

export type Instance = { id: string; name: string; host: string; port: number; maintenanceDatabase: string; username: string; tls: string; containerId?: string; privateName?: string }
type Candidate = { id: string; name: string; image: string; state: string }
type Capabilities = { version: string; storageBytes: number; connections: number; maxConnections: number; createDatabase: boolean; createRole: boolean; superuser: boolean; reasons: string[] }
export type InstanceDetail = { instance: Instance; capabilities: Capabilities }
export const instancePath = (id: string) => '/instances/' + encodeURIComponent(id)

export function usePostgresAction(csrf: string) {
  const query = useQueryClient()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  async function send<T>(path: string, input: unknown): Promise<T | undefined> {
    setBusy(true)
    setError('')
    try {
      return await api<T>(path, { method: 'POST', headers: { 'X-CSRF-Token': csrf }, body: JSON.stringify(input) })
    } catch (failure) {
      setError(errorMessage(failure))
    } finally {
      setBusy(false)
      void query.invalidateQueries({ queryKey: ['postgres'] })
    }
  }
  return { error, busy, send }
}

export function PostgresPage({ csrf, id }: { csrf: string; id?: string }) {
  const client = useQueryClient()
  const [cursor, setCursor] = useState('')
  const listing = useQuery({ queryKey: ['postgres', 'instances', cursor], queryFn: ({ signal }) => api<{ items: Instance[]; nextCursor: string }>('/instances?cursor=' + encodeURIComponent(cursor), { signal }), enabled: !id })
  const candidates = useQuery({ queryKey: ['postgres', 'candidates'], queryFn: ({ signal }) => api<{ items: Candidate[] }>('/instances/candidates', { signal }), enabled: !id })
  const action = usePostgresAction(csrf)
  async function register(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = event.currentTarget
    const f = new FormData(form)
    const result = await action.send<Instance>('/instances', {
      name: String(f.get('name')).trim(), host: String(f.get('host')).trim(), port: Number(f.get('port')),
      username: f.get('username'), password: f.get('password'), tls: f.get('tls'), maintenanceDatabase: f.get('maintenance'), containerId: f.get('container'),
    })
    const password = form.elements.namedItem('password')
    if (password instanceof HTMLInputElement) password.value = ''
    if (result) {
      void client.invalidateQueries({ queryKey: ['postgres'] })
      window.location.assign(instancePath(result.id))
    }
  }
  if (id) return <PostgresDetail id={id} csrf={csrf} />
  return <>
    <h1>PostgreSQL instances</h1>
    <section className="panel activity"><h2>Registered instances</h2>
      {listing.isPending && <p role="status">Loading instances…</p>}
      {listing.isError && <LoadError error={listing.error} retry={() => void listing.refetch()} />}
      {listing.data?.items.length === 0 && <p>No instances registered.</p>}
      <ul>{listing.data?.items.map(item => <li key={item.id}><a href={instancePath(item.id)}>{item.name}</a> · {item.host}:{item.port}</li>)}</ul>
      {listing.data?.nextCursor && <button onClick={() => setCursor(listing.data.nextCursor)}>Next page</button>}
      {cursor && <button onClick={() => setCursor('')}>First page</button>}
    </section>
    <section className="panel activity"><h2>Discovered containers</h2>
      {candidates.isPending && <p role="status">Checking Docker…</p>}
      {candidates.isError && <LoadError error={candidates.error} retry={() => void candidates.refetch()} />}
      {candidates.data?.items.length === 0 && <p>No PostgreSQL containers discovered.</p>}
      <ul>{candidates.data?.items.map(c => <li key={c.id}>{c.name} · {c.image} · {c.state}</li>)}</ul>
    </section>
    <section className="panel"><h2>Register an endpoint</h2>
      <form className="settings-form" onSubmit={register}>
        <label>Instance name<input name="name" required pattern="[a-z0-9][a-z0-9-]{0,47}" /></label>
        <label>Host<input name="host" required /></label>
        <label>Port<input name="port" type="number" min="1" max="65535" defaultValue="5432" required /></label>
        <label>Maintenance database<input name="maintenance" defaultValue="postgres" required /></label>
        <label>Operator username<input name="username" required autoComplete="off" /></label>
        <label>Operator password<input name="password" type="password" required autoComplete="off" /></label>
        <label>Transport<select name="tls"><option value="verify-full">Verify TLS and hostname</option><option value="disable">Plaintext to a private IP</option></select></label>
        <label>Related container<select name="container"><option value="">None</option>{candidates.data?.items.map(c => <option key={c.id} value={c.id}>{c.name}</option>)}</select></label>
        {action.error && <p role="alert">{action.error}</p>}
        <button disabled={action.busy}>Test and register</button>
      </form>
    </section>
    <ProvisionPostgres csrf={csrf} />
  </>
}

function ProvisionPostgres({ csrf }: { csrf: string }) {
  const action = usePostgresAction(csrf)
  const query = useQueryClient()
  const [job, setJob] = useState('')
  return <section className="panel"><h2>Provision a private PostgreSQL instance</h2>
    <form className="settings-form" onSubmit={async event => {
      event.preventDefault()
      const fields = new FormData(event.currentTarget)
      const accepted = await action.send<JobAccepted>('/instances/provision', { name: fields.get('name'), image: fields.get('image') })
      if (accepted) setJob(accepted.jobId)
    }}>
      <label>New instance name<input name="name" required pattern="[a-z0-9][a-z0-9-]{0,47}" /></label>
      <label>Preloaded PostgreSQL 18 image digest<input name="image" required placeholder="docker.io/library/postgres@sha256:…" /></label>
      {action.error && <p role="alert">{action.error}</p>}
      <button disabled={action.busy}>Provision instance</button>
    </form>
    {job && <JobStatus id={job} invalidate={() => { void query.invalidateQueries({ queryKey: ['postgres'] }) }} />}
  </section>
}

function PostgresDetail({ id, csrf }: { id: string; csrf: string }) {
  const path = instancePath(id)
  const detail = useQuery({ queryKey: ['postgres', id, 'detail'], queryFn: ({ signal }) => api<InstanceDetail>(path, { signal }) })
  const [showLogs, setShowLogs] = useState(false)
  const logs = useQuery({ queryKey: ['postgres', id, 'logs'], queryFn: ({ signal }) => api<{ items: string[]; available: boolean }>(path + '/logs', { signal }), enabled: showLogs })
  return <>
    <a href="/instances">PostgreSQL instances</a>
    <h1>{detail.data?.instance.name ?? 'PostgreSQL instance'}</h1>
    {detail.isPending && <p role="status">Connecting to PostgreSQL…</p>}
    {detail.isError && <LoadError error={detail.error} retry={() => void detail.refetch()} />}
    {detail.data && <section className="panel">
      <h2>Server status</h2>
      <dl>
        <dt>Endpoint</dt><dd>{detail.data.instance.privateName ?? detail.data.instance.host}:{detail.data.instance.port}</dd>
        <dt>Version</dt><dd>{detail.data.capabilities.version}</dd>
        <dt>Maintenance database storage</dt><dd>{detail.data.capabilities.storageBytes.toLocaleString()} bytes</dd>
        <dt>Client connections</dt><dd>{detail.data.capabilities.connections} / {detail.data.capabilities.maxConnections}</dd>
      </dl>
      <ul>{detail.data.capabilities.reasons.map(reason => <li key={reason}>{reason}</li>)}</ul>
      <button onClick={() => void detail.refetch()}>Refresh status</button>
    </section>}
    {detail.data && <PostgresDatabases detail={detail.data} csrf={csrf} />}
    {detail.data && <PostgresRoles detail={detail.data} csrf={csrf} />}
    {detail.data && <PostgresConnections instance={detail.data.instance} csrf={csrf} />}
    <section className="panel"><h2>Recent log severity</h2>
      <button onClick={() => { if (showLogs) void logs.refetch(); else setShowLogs(true) }}>Load PostgreSQL log events</button>
      {showLogs && logs.isPending && <p role="status">Reading logs…</p>}
      {logs.isError && <LoadError error={logs.error} retry={() => void logs.refetch()} />}
      {logs.data && (logs.data.items.length ? <ul>{logs.data.items.map((event, index) => <li key={index}>{event}</li>)}</ul> : <p>{logs.data.available ? 'No recognized events in the recent tail.' : 'Container logs unavailable.'}</p>)}
    </section>
  </>
}
