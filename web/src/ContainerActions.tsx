import { type FormEvent, useEffect, useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from './api'
import { type Collection, type Container, type Item } from './resources'
import { bytes, LoadError } from './display'

export type JobAccepted = { jobId: string; state: string }
type Job = { state: string; message: string }
type Preview = { confirmation: string; expectedRevision: string; name: string; id: string; loss: string; mounts: Container['mounts'] }

export function JobStatus({ id, invalidate }: { id: string; invalidate: () => void }) {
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
    }
  }, [id, state, invalidate])
  if (query.isError) return <LoadError error={query.error} retry={() => void query.refetch()} />
  return <p role="status">{state?.replaceAll('_', ' ') ?? 'Queued'}{query.data?.message ? ' · ' + query.data.message : ''}</p>
}

export function ContainerActions({ container: c, csrf }: { container: Container; csrf: string }) {
  const client = useQueryClient()
  const [job, setJob] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [preview, setPreview] = useState<Preview>()
  const [name, setName] = useState('')
  const [stopped, setStopped] = useState(false)
  const [network, setNetwork] = useState('')
  const networks = useQuery({
    queryKey: ['container-networks'],
    queryFn: ({ signal }) => api<Collection<Item>>('/networks?limit=200', { signal }),
    enabled: c.ownership === 'managed' && !!c.canManage && !c.composeProject,
  })
  const path = '/containers/' + c.id
  const headers = { 'X-CSRF-Token': csrf }
  async function action(action: string, options: Record<string, unknown> = {}) {
    setBusy(true)
    setError('')
    try {
      const result = await api<JobAccepted>(path + '/actions', {
        method: 'POST', headers: { ...headers, 'Idempotency-Key': crypto.randomUUID() },
        body: JSON.stringify({ action, expectedRevision: c.revision, ...options }),
      })
      setJob(result.jobId)
      setStopped(false)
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
    try { setPreview(await api<Preview>(path + '/remove-preview', { method: 'POST', headers })) }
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
  if (c.ownership === 'self') return <p>This container runs InfraLite. Lifecycle controls are disabled.</p>
  const controlled = ['managed', 'operator-controlled'].includes(c.ownership)
  const removable = c.ownership === 'managed' && ['exited', 'created', 'dead'].includes(c.state)
  return <section className="panel activity">
    <h2>Lifecycle</h2>
    <div className="controls">
      {c.ownership === 'discovered' && <button disabled={busy} onClick={() => void action('enable-control')}>Enable lifecycle control</button>}
      {c.canManage && ['discovered', 'operator-controlled'].includes(c.ownership) && <button disabled={busy} onClick={() => void action('enable-management')}>Manage this container</button>}
      {c.ownership === 'drifted' && <button disabled={busy || !c.canManage} onClick={() => void action('refresh-baseline')}>Accept current settings as baseline</button>}
      {controlled && ['exited', 'created'].includes(c.state) && <button disabled={busy || !stopped && !!job} onClick={() => void action('start')}>Start</button>}
      {controlled && c.state === 'running' && <>
        <button disabled={busy || !stopped && !!job} onClick={() => void action('stop')}>Stop</button>
        <button disabled={busy || !stopped && !!job} onClick={() => void action('pause')}>Pause</button>
        <button disabled={busy || !stopped && !!job} onClick={() => void action('restart')}>Restart</button>
      </>}
      {controlled && c.state === 'paused' && <button disabled={busy || !stopped && !!job} onClick={() => void action('resume')}>Resume</button>}
      {removable && <button className="danger" disabled={busy} onClick={() => void prepareRemove()}>Preview removal</button>}
      {c.canRelease && <button disabled={busy} onClick={() => void action('release-control')}>Release control</button>}
    </div>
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
        <button disabled={busy}>Apply settings</button>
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
        <button disabled={busy || !network}>{c.networkIds.includes(network) ? 'Disconnect network' : 'Connect network'}</button>
      </form>}
    </details>}
    {preview && <form className="settings-form" aria-label="Confirm removal" onSubmit={e => {
      e.preventDefault()
      void action('remove', { confirmation: preview.confirmation, expectedRevision: preview.expectedRevision, confirmName: name })
    }}>
      <h3>Remove {preview.name}</h3><p>{preview.loss}</p><p><code>{preview.id}</code></p>
      <ul>{preview.mounts.map(m => <li key={m.destination}>{m.name || m.type} · {m.destination}</li>)}</ul>
      <label>Type {preview.name} to confirm<input value={name} onChange={e => setName(e.target.value)} required /></label>
      <div className="controls"><button className="danger" disabled={busy || name !== preview.name}>Remove container</button>
        <button type="button" onClick={() => setPreview(undefined)}>Cancel</button></div>
    </form>}
    {error && <p role="alert">{error}</p>}
    {job && <JobStatus id={job} invalidate={() => {
      setStopped(true)
      void client.invalidateQueries({ queryKey: ['container', c.id] })
      void client.invalidateQueries({ queryKey: ['inventory'] })
      void client.invalidateQueries({ queryKey: ['overview'] })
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
