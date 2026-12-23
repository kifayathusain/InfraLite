import { type FormEvent, useEffect, useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from './api'
import { type Collection, type Container, type Item } from './resources'
import { bytes, LoadError } from './display'

export type JobAccepted = { jobId: string; state: string }
type Job = { state: string; message: string }
type Preview = { confirmation: string; expectedRevision: string; name: string; id: string; loss: string; image: string; state: string; ports?: string[]; appId?: string; routes?: { domain: string; removable: boolean }[]; routesAvailable?: boolean; routeConfirmation?: string; mounts: Container['mounts'] }

export function JobStatus({ id, invalidate, onSuccess }: { id: string; invalidate: () => void; onSuccess?: () => void }) {
  const query = useQuery({
    queryKey: ['job', id], queryFn: ({ signal }) => api<Job>('/jobs/' + id, { signal }),
    refetchInterval: q => !q.state.data || ['queued', 'running'].includes(q.state.data.state) ? 750 : false,
    refetchIntervalInBackground: false,
  })
  const handled = useRef("")
  const state = query.data?.state
  useEffect(() => {
    if (handled.current !== id && state && !['queued', 'running'].includes(state)) {
      handled.current = id
      invalidate()
      if (state === "succeeded") onSuccess?.()
    }
  }, [id, state, invalidate, onSuccess])
  if (query.isError) return <LoadError error={query.error} retry={() => void query.refetch()} />
  return <p role="status">{state?.replaceAll('_', ' ') ?? 'Queued'}{query.data?.message ? ' · ' + query.data.message : ''}</p>
}

export function invalidateContainerViews(client: ReturnType<typeof useQueryClient>) {
  for (const scope of ['container', 'inventory', 'overview', 'applications', 'application', 'deployments']) {
    void client.invalidateQueries({ queryKey: [scope] })
  }
}

export function ContainerActions({ container: c, csrf, appId }: { container: Container; csrf: string; appId?: string }) {
  const client = useQueryClient()
  const [job, setJob] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [preview, setPreview] = useState<Preview>()
  const [name, setName] = useState('')
  const [removeRoutes, setRemoveRoutes] = useState(false)
  const [finished, setFinished] = useState(false)
  const [adoption, setAdoption] = useState<{ container: Container; levels: Record<string, string[]> }>()
  const [level, setLevel] = useState('operator-controlled')
  const dialog = useRef<HTMLDialogElement>(null)
  const pending = busy || (!!job && !finished)
  useEffect(() => {
    if (adoption || preview) dialog.current?.showModal()
    else dialog.current?.close()
  }, [adoption, preview])
  const [network, setNetwork] = useState('')
  const networks = useQuery({
    queryKey: ['container-networks'],
    queryFn: ({ signal }) => api<Collection<Item>>('/networks?limit=200', { signal }),
    enabled: c.ownership === 'managed' && !!c.canManage && !c.composeProject,
  })
  const path = '/containers/' + c.id
  const headers = { 'X-CSRF-Token': csrf }
  const ownerPath = appId ? '/apps/' + appId : path
  async function action(action: string, options: Record<string, unknown> = {}) {
    if (pending) return
    setBusy(true)
    setError('')
    try {
      const endpoint = action === 'adopt' ? path + '/adopt' : action === 'release-control' ? path + '/release' : ownerPath + (appId && action === 'remove' ? '/remove' : '/actions')
      const result = await api<JobAccepted>(endpoint, {
        method: 'POST', headers: { ...headers, 'Idempotency-Key': crypto.randomUUID() },
        body: JSON.stringify({ ...(!['adopt', 'release-control'].includes(action) && { action }), expectedRevision: c.revision, ...options }),
      })
      setJob(result.jobId)
      setFinished(false)
      setAdoption(undefined)
      setPreview(undefined)
      setName('')
    } catch (failure) {
      setError(errorMessage(failure))
      void client.invalidateQueries({ queryKey: ['container', c.id] })
    } finally { setBusy(false) }
  }
  async function prepareRemove() {
    setBusy(true)
    setError('')
    try { setRemoveRoutes(false); setPreview(await api<Preview>(ownerPath + '/remove-preview', { method: 'POST', headers })) }
    catch (failure) { setError(errorMessage(failure)) }
    finally { setBusy(false) }
  }
  function update(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const fields = new FormData(event.currentTarget)
    const policy = String(fields.get('restartPolicy'))
    const memory = String(fields.get('memory'))
    const cpu = String(fields.get('cpu'))
    const retries = String(fields.get('retries'))
    void action('update', {
      restartPolicy: policy || undefined, restartRetries: policy === 'on-failure' ? Number(retries) : undefined,
      memoryBytes: memory ? Math.round(Number(memory) * 2 ** 20) : undefined,
      nanoCpus: cpu ? Math.round(Number(cpu) * 10 ** 9) : undefined,
    })
  }
  async function prepareAdoption() {
    setBusy(true)
    setError('')
    try {
      const result = await api<NonNullable<typeof adoption>>(path + '/adoption-preview', { method: 'POST', headers })
      setLevel('')
      setAdoption(result)
    } catch (failure) { setError(errorMessage(failure)) }
    finally { setBusy(false) }
  }
  const labels: Record<string, string> = { start: 'Start', stop: 'Stop', restart: 'Restart', pause: 'Pause', resume: 'Resume' }
  const runtime = c.state === 'running' ? ['stop', 'restart', 'pause'] : c.state === 'paused' ? ['resume'] : ['start']
  return <section className="activity">
    <h2>Lifecycle</h2>
    <div className="controls">
      {runtime.map(operation => {
        const reason = c.capabilities?.[operation] ?? 'Lifecycle permission is unavailable.'
        return <button key={operation} aria-disabled={pending || !!reason} title={reason || labels[operation]} onClick={() => { if (!reason) void action(operation) }}>{labels[operation]}</button>
      })}
      {c.canManage && ['discovered', 'operator-controlled'].includes(c.ownership) && <button disabled={pending} onClick={() => void prepareAdoption()}>Manage ownership</button>}
      {c.ownership === 'drifted' && <button disabled={pending || !c.canManage} onClick={() => void action('refresh-baseline')}>Accept current settings as baseline</button>}
      <button className="danger" aria-disabled={pending || c.capabilities?.remove !== ''} title={c.capabilities?.remove || 'Preview removal'} onClick={() => { if (!pending && c.capabilities?.remove === '') void prepareRemove() }}>Preview removal</button>
      {c.canRelease && <button disabled={pending} onClick={() => void action('release-control')}>Release control</button>}
    </div>
    {c.appId && !appId && <p><a href={'/apps/' + c.appId}>Open application configuration</a></p>}
    {c.composeProject && <p><a href={c.projectId ? '/projects/' + c.projectId : '/projects'}>Open Compose project</a></p>}
    {c.capabilities?.[runtime[0]] && <p>{c.capabilities[runtime[0]]}</p>}
    {c.ownership === 'managed' && ['created', 'exited', 'running'].includes(c.state) && <details>
      <summary>Restart and resource settings</summary>
      <form onSubmit={update} className="settings-form">
        <label>Restart policy<select name="restartPolicy" defaultValue="">
          <option value="">Keep {c.restartPolicy || 'no'}</option><option value="no">No automatic restart</option><option value="always">Always</option>
          <option value="unless-stopped">Unless stopped</option><option value="on-failure">On failure</option>
        </select></label>
        <label>On-failure retry limit<input name="retries" type="number" min="0" max="100" defaultValue={c.restartRetries ?? 0} /></label>
        <label>Memory limit in MiB<input name="memory" type="number" min="6" placeholder={c.memoryBytes ? String(c.memoryBytes / 2 ** 20) : 'Keep current'} /></label>
        <label>CPU limit in cores<input name="cpu" type="number" min=".01" max="256" step=".01" placeholder={c.nanoCpus ? String(c.nanoCpus / 10 ** 9) : 'Keep current'} /></label>
        <button disabled={pending}>Apply settings</button>
      </form>
    </details>}
    {c.ownership === 'managed' && c.canManage && !c.composeProject && <details>
      <summary>Network connections</summary>
      {networks.isPending && <p role="status">Loading networks…</p>}
      {networks.isError && <LoadError error={networks.error} retry={() => void networks.refetch()} />}
      {networks.data && <form className="settings-form" onSubmit={event => {
        event.preventDefault()
        void action(c.networkIds.includes(network) ? 'disconnect' : 'connect', { networkId: network })
      }}>
        <label>Network<select value={network} onChange={e => setNetwork(e.target.value)} required>
          <option value="">Choose a local bridge network</option>
          {networks.data.items.filter(item => item.driver === 'bridge' && item.name !== 'bridge').map(item =>
            <option key={item.id} value={item.id}>{item.name}{c.networkIds.includes(item.id) ? ' (connected)' : ''}</option>)}
        </select></label>
        <button disabled={pending || !network}>{c.networkIds.includes(network) ? 'Disconnect network' : 'Connect network'}</button>
      </form>}
    </details>}
    <dialog ref={dialog} aria-label={preview ? 'Confirm removal' : 'Adoption preview'} onClose={() => { setAdoption(undefined); setPreview(undefined); setName('') }}>
      {adoption && <form className="settings-form" onSubmit={e => {
        e.preventDefault()
        void action('adopt', { level, expectedRevision: adoption.container.revision })
      }}>
        <h3>Manage {adoption.container.name}</h3>
        <p><code>{adoption.container.id}</code></p>
        <p>{adoption.container.image}</p>
        <p>Networks {adoption.container.networkIds.join(', ') || 'None'}</p>
        <p>Published ports {adoption.container.ports?.join(', ') || 'None'}</p>
        <ul>{adoption.container.mounts?.map(m => <li key={m.destination}>{m.name || m.type} · {m.destination}</li>)}</ul>
        <label>Management level<select value={level} onChange={e => setLevel(e.target.value)} required>
          <option value="">Choose permissions</option>
          {c.ownership === 'discovered' && <option value="operator-controlled">Lifecycle controlled</option>}
          <option value="managed">Fully managed</option>
        </select></label>
        {level && <p>Allowed operations {adoption.levels[level]?.join(', ')}</p>}
        <div className="controls"><button disabled={pending || !level}>Confirm adoption</button><button type="button" onClick={() => setAdoption(undefined)}>Cancel</button></div>
      </form>}
      {preview && <form className="settings-form" onSubmit={e => {
        e.preventDefault()
        void action('remove', { confirmation: preview.confirmation, expectedRevision: preview.expectedRevision, confirmName: name, removeRoutes, routeConfirmation: removeRoutes ? preview.routeConfirmation : undefined })
      }}>
        <h3>Remove {preview.name}</h3><p>{preview.loss}</p><p><code>{preview.id}</code></p>
        <p>{preview.image} · {preview.state}</p>
        {preview.appId && <p>Application configuration and deployment history will be preserved.</p>}
        <p>Published ports {preview.ports?.join(', ') || 'None'}</p>
        {preview.routes?.length ? <ul aria-label="Associated Caddy routes">{preview.routes.map(route => <li key={route.domain}>{route.domain} · {route.removable ? 'InfraLite managed' : 'Preserved'}</li>)}</ul> : null}
        {preview.routesAvailable && !preview.routes?.length && <p>No associated Caddy routes were found.</p>}
        {preview.routesAvailable === false && <p>Caddy association could not be checked. Routes will be preserved.</p>}
        {preview.routeConfirmation && <label><input type="checkbox" checked={removeRoutes} onChange={e => setRemoveRoutes(e.target.checked)} /> Remove the associated InfraLite-managed Caddy routes</label>}
        <ul>{preview.mounts?.map(m => <li key={m.destination}>{m.name || m.type} · {m.destination}</li>)}</ul>
        <label>Type {preview.name} to confirm<input value={name} onChange={e => setName(e.target.value)} required /></label>
        <div className="controls"><button className="danger" disabled={pending || name !== preview.name}>{preview.state === 'running' ? 'Stop and remove' : 'Remove container'}</button>
          <button type="button" onClick={() => setPreview(undefined)}>Cancel</button></div>
      </form>}
      {(preview || adoption) && error && <p role="alert">{error}</p>}
    </dialog>
    {error && !preview && !adoption && <p role="alert">{error}</p>}
    {job && <JobStatus id={job} invalidate={() => {
      invalidateContainerViews(client)
      setFinished(true)
    }} />}
  </section>
}

type Stats = { cpuPercent: number | null; memoryBytes: number; memoryLimit: number; network: { received: number; sent: number } }

export function ContainerStats({ id }: { id: string }) {
  const query = useQuery({
    queryKey: ['container-stats', id], queryFn: ({ signal }) => api<Stats>('/containers/' + id + '/stats', { signal }),
    refetchInterval: 10_000, refetchIntervalInBackground: false,
  })
  return <section className="panel activity"><h2>Container usage</h2>
    {query.isPending && <p role="status">Sampling usage…</p>}
    {query.isError && <LoadError error={query.error} retry={() => void query.refetch()} />}
    {query.data && <p>CPU {query.data.cpuPercent === null ? 'unavailable' : query.data.cpuPercent.toFixed(1) + '%'} · Memory {bytes(query.data.memoryBytes)} / {bytes(query.data.memoryLimit)} · Network {bytes(query.data.network.received)} received / {bytes(query.data.network.sent)} sent</p>}
  </section>
}

export function ContainerLogs({ id }: { id: string }) {
  const [tail, setTail] = useState(100)
  const [stream, setStream] = useState('both')
  const [since, setSince] = useState('')
  const [filter, setFilter] = useState('')
  const [logs, setLogs] = useState('')
  const [state, setState] = useState('')
  const [live, setLive] = useState('')
  const url = '/api/v1/containers/' + id + '/logs?' + new URLSearchParams({
    tail: String(tail), stream, ...(since && Number.isFinite(new Date(since).getTime()) ? { since: new Date(since).toISOString() } : {}),
  })
  useEffect(() => {
    if (!live) return
    const source = new EventSource(live)
    source.onopen = () => setState('Following logs')
    source.addEventListener('log', e => {
      const segment = JSON.parse(e.data) as string
      setLogs(value => (value + segment).slice(-256 * 1024))
    })
    source.onerror = () => {
      source.close()
      setState('Live stream closed. Select Follow logs to reconnect.')
      setLive('')
    }
    return () => source.close()
  }, [live])
  async function read() {
    setLive('')
    setState('Loading logs…')
    try {
      const result = await fetch(url, { cache: 'no-store' })
      if (!result.ok) throw new Error('Could not load logs. Check the container and retry.')
      setLogs(await result.text())
      setState('')
    } catch (failure) { setState(errorMessage(failure)) }
  }
  return <section className="panel activity">
    <h2>Logs</h2>
    <form className="settings-form" onSubmit={e => { e.preventDefault(); void read() }}>
      <label>Tail lines<input type="number" min="1" max="500" value={tail} onChange={e => setTail(Number(e.target.value))} required /></label>
      <label>Stream<select value={stream} onChange={e => setStream(e.target.value)}><option value="both">Both streams</option><option value="stdout">Standard output</option><option value="stderr">Standard error</option></select></label>
      <label>Since<input type="datetime-local" value={since} onChange={e => setSince(e.target.value)} /></label>
      <label>Filter displayed lines<input type="search" value={filter} onChange={e => setFilter(e.target.value)} /></label>
      <div className="controls">
        <button>Load logs</button>
        <button type="button" disabled={tail < 1 || tail > 500} onClick={() => {
          if (live) { setLive(''); setState('Live stream stopped.') }
          else { setLogs(''); setState('Connecting…'); setLive(url + '&follow=1') }
        }}>{live ? 'Stop following' : 'Follow logs'}</button>
        <a href={url + '&download=1'} download>Download logs</a>
      </div>
    </form>
    {state && <p role="status">{state}</p>}
    <pre tabIndex={0} aria-label="Container log output">{filter ? logs.split('\n').filter(line => line.toLowerCase().includes(filter.toLowerCase())).join('\n') : logs}</pre>
  </section>
}
