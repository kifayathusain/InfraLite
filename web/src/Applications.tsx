import { ApplicationDomains, domainSettings, type Domains } from './ApplicationDomains'
import { ApplicationConfiguration, type Storage, type Variable } from './ApplicationConfiguration'
import { type FormEvent, useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from './api'
import { ContainerActions, ContainerLogs, ContainerStats, invalidateContainerViews, JobStatus, type JobAccepted } from './ContainerActions'
import { LoadError } from './display'
import type { Collection, Container, Item } from './resources'

export type Settings = {
  domains?: Domains
  image: string; imageDigest?: string; registryId?: string; pullPolicy: string; networkId: string; internalPort: number
  loopbackPort?: number; restartPolicy: string; memoryBytes?: number; nanoCpus?: number
  health: { path: string; timeoutSeconds: number }; dockerHealth?: { path: string; timeoutSeconds: number }; env?: Variable[]; mounts?: Storage[]
}
type Draft = { name: string; config: Settings }
export type AppRecord = Draft & { id: string; revision: number; activeDeployment?: string; runtime?: string; containerId?: string; endpoint?: string; dnsStatus?: string; certificateStatus?: string }
type Deployment = { id: string; containerId?: string; digest: string; state: string; revision: number; createdAt: string }
type Effective = Draft & { image: { digest: string; pinned: string; platform: string } }
type RegistryChoice = { id: string; name: string }

export const mutation = (csrf: string, method: string, body?: unknown, key?: string) => ({
  method, headers: { 'X-CSRF-Token': csrf, ...(key ? { 'Idempotency-Key': key } : {}) },
  body: body === undefined ? undefined : JSON.stringify(body),
})

export function ApplicationsPage({ csrf, id }: { csrf: string; id?: string }) {
  return id ? <AppDetail csrf={csrf} id={id} /> : <Apps csrf={csrf} />
}

function Apps({ csrf }: { csrf: string }) {
  const [cursor, setCursor] = useState('')
  const fromInventory = new URLSearchParams(location.search).has('create')
  const [creating, setCreating] = useState(fromInventory)
  const apps = useQuery({ queryKey: ['applications', cursor], queryFn: ({ signal }) => api<Collection<AppRecord>>('/apps?cursor=' + cursor, { signal }) })
  return <>
    <h1>Applications</h1>
    {!creating && <button onClick={() => setCreating(true)}>New application</button>}
    {creating && <AppWizard csrf={csrf} quickEntry={fromInventory} close={() => setCreating(false)} />}
    {apps.isPending && <p role="status">Loading applications…</p>}
    {apps.isError && <LoadError error={apps.error} retry={() => void apps.refetch()} />}
    {apps.data?.items.length === 0 && <p>No applications yet.</p>}
    <div className="card-grid">{apps.data?.items.map(app => <section className="panel" key={app.id}>
      <h2><a href={'/apps/' + app.id}>{app.name}</a></h2><p>{app.config.image}</p><p>{runtimeLabel(app.runtime)}</p>
      {app.containerId && <ApplicationRuntimeDisclosure app={app} csrf={csrf} />}
    </section>)}</div>
    {apps.data?.nextCursor && <button onClick={() => setCursor(apps.data.nextCursor)}>Next applications</button>}
    {cursor && <button onClick={() => setCursor('')}>First page</button>}
  </>
}

function AppWizard({ csrf, close, quickEntry }: { csrf: string; close: () => void; quickEntry: boolean }) {
  const [quick, setQuick] = useState(quickEntry)
  const [saved, setSaved] = useState<AppRecord>()
  const images=useQuery({queryKey:['app-images'],queryFn:({signal})=>api<Collection<Item>>('/images?limit=200',{signal})})
  const networks = useQuery({ queryKey: ['app-networks'], queryFn: ({ signal }) => api<Collection<Item>>('/networks?limit=200', { signal }) })
  const registries = useQuery({ queryKey: ['registries', 'choices'], queryFn: ({ signal }) => api<Collection<RegistryChoice>>('/registries?limit=200', { signal }) })
  const [draft, setDraft] = useState<Draft>()
  const [preview, setPreview] = useState<Effective>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  async function review(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const f = new FormData(event.currentTarget)
    const value = (key: string) => String(f.get(key) ?? '')
    const config: Settings = {
      image: value('tag') ? value('image') + ':' + value('tag') : value('image'), registryId: value('registry'), pullPolicy: value('policy') || 'if-missing', networkId: value('network'),
      internalPort: Number(value('port')), loopbackPort: Number(value('hostPort')), restartPolicy: value('restart'),
      memoryBytes: Number(value('memory')) * 2 ** 20, nanoCpus: Math.round(Number(value('cpu')) * 1e9),
      health: { path: value('health'), timeoutSeconds: Number(value('timeout')) || 10 },
      dockerHealth: value('dockerHealth') ? { path: value('dockerHealth'), timeoutSeconds: Number(value('dockerHealthTimeout')) || 5 } : undefined, domains: domainSettings(f),
    }
    const next = { name: value('name'), config }
    setDraft(next)
    setBusy(true)
    setError('')
    try { setPreview(await api<Effective>('/apps/preview', mutation(csrf, 'POST', next))) }
    catch (failure) { setError(errorMessage(failure)) }
    finally { setBusy(false) }
  }
  async function save() {
    if (!draft || !preview) return
    setBusy(true)
    setError('')
    try {
      const app = saved ?? await api<AppRecord>('/apps', mutation(csrf, 'POST', { ...draft, config: { ...draft.config, imageDigest: preview.image.digest } }))
      setSaved(app)
      if (quick) {
        const queued = await api<JobAccepted>('/apps/' + app.id + '/deployments', mutation(csrf, 'POST', { expectedRevision: app.revision }, app.id))
        window.location.assign('/apps/' + app.id + '?job=' + queued.jobId)
      } else window.location.assign('/apps/' + app.id)
    } catch (failure) { setError(errorMessage(failure)) }
    finally { setBusy(false) }
  }
  return <section className="panel activity">
    <h2>{quickEntry ? 'Create container' : 'Configure application'}</h2>
    {quickEntry && <div className="controls">
      <button aria-pressed={quick} disabled={busy || !!saved} onClick={() => { setQuick(true); setPreview(undefined) }}>Quick deployment</button>
      <button aria-pressed={!quick} disabled={busy || !!saved} onClick={() => { setQuick(false); setPreview(undefined) }}>Advanced deployment</button>
    </div>}
    {networks.isError && <LoadError error={networks.error} retry={() => void networks.refetch()} />}
    {registries.isError && <LoadError error={registries.error} retry={() => void registries.refetch()} />}
    <form hidden={!!saved} className="settings-form" onSubmit={e => void review(e)} onChange={() => setPreview(undefined)}>
      <label>Application name<input name="name" required minLength={3} maxLength={40} pattern="[a-z][a-z0-9\-]{1,38}[a-z0-9]" /></label>
      <p>Choose a local image or enter a Docker Hub or GHCR reference. {!quick && 'Save a draft to configure variables, encrypted secrets and storage before deploying.'}</p>
      <datalist id="image-choices">{images.data?.items.map(i=><option value={i.id} key={i.id}>{i.tags?.join(', ')||i.name}</option>)}</datalist>
      {images.isError&&<LoadError error={images.error} retry={()=>void images.refetch()}/>}
      <label>Image reference or local ID<input name="image" list="image-choices" placeholder="alpine:3.23" required maxLength={255} /></label>
      <label>Registry credentials<select name="registry"><option value="">Anonymous</option>{registries.data?.items.map(r => <option key={r.id} value={r.id}>{r.name}</option>)}</select></label>
      {quick && <label>Image tag (optional)<input name="tag" pattern="[A-Za-z0-9_][A-Za-z0-9_.\-]{0,127}" placeholder="Use with an untagged repository" /></label>}
      {!quick && <label>Pull policy<select name="policy"><option value="if-missing">Use local if available</option><option value="always">Check upstream</option><option value="never">Local only</option></select></label>}
      <label>Bridge network<select name="network" required defaultValue=""><option value="">Choose a user-defined bridge</option>{networks.data?.items.filter(n => n.driver === 'bridge' && n.name !== 'bridge').map(n => <option value={n.id} key={n.id}>{n.name}</option>)}</select></label>
      <label>Internal HTTP port<input name="port" type="number" min="1" max="65535" defaultValue="8080" required /></label>
      <label>Optional loopback port<input name="hostPort" type="number" min="1024" max="65535" /></label>
      <label>Restart policy<select name="restart" defaultValue="unless-stopped"><option value="no">No automatic restart</option><option value="unless-stopped">Unless stopped</option><option value="always">Always</option><option value="on-failure">On failure</option></select></label>
      {!quick && <><fieldset><legend>Resources and readiness</legend>
      <label>CPU cores<input name="cpu" type="number" min="0" max="256" step="0.01" /></label>
      <label>Memory MiB<input name="memory" type="number" min="6" max="1048576" /></label>
      <label>Optional Docker health path<input name="dockerHealth" placeholder="/health" /></label>
      <label>Docker health timeout in seconds<input name="dockerHealthTimeout" type="number" min="1" max="30" defaultValue="5" /></label>
      <p>The image needs wget for this HTTP check.</p>
      <label>Optional readiness path<input name="health" placeholder="/health" /></label>
      <label>Readiness timeout in seconds<input name="timeout" type="number" min="1" max="60" defaultValue="10" /></label>
      </fieldset><ApplicationDomains /></>}
      <div className="controls"><button disabled={busy || networks.isPending}>Review configuration</button><button type="button" onClick={close}>Cancel</button></div>
    </form>
    {error && <p role="alert">{error}</p>}
    {preview && <section>
      <h3>Effective settings</h3>
      <p><code>{preview.image.pinned}</code> · {preview.image.platform}</p>
      <p>Container port {preview.config.internalPort} · {preview.config.loopbackPort ? 'Host 127.0.0.1:' + preview.config.loopbackPort : 'Internal network only'}</p>
      <p>{preview.config.health.path ? 'Readiness ' + preview.config.health.path : 'Container running check'}</p>
      <button disabled={busy} onClick={() => void save()}>{quick ? 'Deploy' : 'Save application'}</button>
      {saved && <a href={'/apps/' + saved.id}>Open saved application</a>}
    </section>}
  </section>
}

type ReleasePlan = { config: Settings; image: { digest: string; pinned: string }; strategy: string; downtime: boolean }
type ReleaseMode = 'apply' | 'upgrade' | 'redeploy' | 'rollback'

function AppDetail({ id, csrf }: { id: string; csrf: string }) {
  const client = useQueryClient()
  const [job, setJob] = useState(() => new URLSearchParams(location.search).get('job') ?? '')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [pending, setPending] = useState(!!job)
  const [key, setKey] = useState(() => crypto.randomUUID())
  const [release, setRelease] = useState<{ mode: ReleaseMode; sourceId?: string; plan: ReleasePlan; revision: number }>()
  const [confirm, setConfirm] = useState(false)
  const [cursor, setCursor] = useState('')
  const app = useQuery({ queryKey: ['application', id], queryFn: ({ signal }) => api<AppRecord>('/apps/' + id, { signal }) })
  const history = useQuery({ queryKey: ['deployments', id, cursor], queryFn: ({ signal }) => api<Collection<Deployment>>('/apps/' + id + '/deployments?cursor=' + cursor, { signal }) })
  async function previewRelease(revision: number, mode: ReleaseMode, sourceId?: string) {
    setBusy(true)
    setError('')
    setConfirm(false)
    setRelease(undefined)
    try {
      const plan = await api<ReleasePlan>('/apps/' + id + '/deployment-preview', mutation(csrf, 'POST', { expectedRevision: revision, mode, sourceId }))
      setRelease({ mode, sourceId, plan, revision })
    } catch (failure) { setError(errorMessage(failure)) }
    finally { setBusy(false) }
  }
  async function deploy(revision: number) {
    setBusy(true)
    setError('')
    try {
            const endpoint = release?.mode === 'rollback' ? '/deployments/' + release.sourceId + '/rollback' : '/apps/' + id + '/deployments'
      const queued = await api<JobAccepted>(endpoint, mutation(csrf, 'POST', {
        expectedRevision: revision, mode: release?.mode, expectedDigest: release?.plan.image.digest, confirmDowntime: confirm,
      }, key))
      setRelease(undefined)
      setJob(queued.jobId)
      setPending(true)
      setKey(crypto.randomUUID())
    } catch (failure) { setError(errorMessage(failure)) }
    finally { setBusy(false) }
  }
  if (app.isPending) return <p role="status">Loading application…</p>
  if (app.isError) return <LoadError error={app.error} retry={() => void app.refetch()} />
  const record = app.data
  const active = history.data?.items.find(d => d.id === record.activeDeployment)
  return <>
    <a href="/apps">All applications</a>
    <h1>{record.name}</h1>
    <p role="status">{runtimeLabel(record.runtime)}</p>
    {record.containerId && <ApplicationRuntime app={record} csrf={csrf} />}
    <section className="panel">
      <h2>Desired configuration</h2>
      <p>{record.config.image} · Revision {record.revision}</p>
      {record.endpoint && <p>Active endpoint <code>{record.endpoint}</code></p>}
      {record.dnsStatus && <dl><dt>Public DNS</dt><dd>{record.dnsStatus}</dd><dt>Certificate</dt><dd>{record.certificateStatus || 'unknown'}</dd></dl>}
      <p>Internal port {record.config.internalPort} · {record.config.loopbackPort ? 'Host 127.0.0.1:' + record.config.loopbackPort : 'Internal network only'}</p>
      {(!record.activeDeployment || active && active.revision !== record.revision) && <button disabled={busy || pending} onClick={() => active ? void previewRelease(record.revision, 'apply') : void deploy(record.revision)}>{active ? 'Recreate using saved revision' : record.runtime === 'missing' ? 'Redeploy application' : 'Deploy application'}</button>}
      {active && <div className="controls">
        <button disabled={busy || pending} onClick={() => void previewRelease(record.revision, 'upgrade')}>Check for upgrade</button>
        <button disabled={busy || pending} onClick={() => void previewRelease(record.revision, 'redeploy')}>Preview redeploy</button>
      </div>}
      {release && <section>
        <h3>Review {release.mode}</h3>
        <p><code>{release.plan.image.pinned}</code></p>
        <p>{release.plan.downtime ? 'The current workload will stop before starting the replacement to preserve its port or writable volumes.' : 'The candidate is checked before the application endpoint moves.'}</p>
        <p>Rollback restores the recorded image and settings. Data and schema changes require their own recovery.</p>
        {release.plan.downtime && <label><input type="checkbox" checked={confirm} onChange={e => setConfirm(e.target.checked)} /> Confirm planned downtime</label>}
        <div className="controls"><button disabled={busy || pending || release.plan.downtime && !confirm} onClick={() => void deploy(release.revision)}>{release.mode === 'apply' ? 'Deploy saved revision' : 'Apply ' + release.mode}</button><button onClick={() => setRelease(undefined)}>Cancel review</button></div>
      </section>}
      {job && <JobStatus id={job} invalidate={() => {
        setPending(false)
        void client.invalidateQueries({ queryKey: ['application', id] })
        invalidateContainerViews(client)
      }} />}
      {error && <p role="alert">{error}</p>}
    </section>
    <DeleteApplication app={record} csrf={csrf} disabled={pending} />
    <ApplicationConfiguration key={record.revision} app={record} csrf={csrf} />
    <section className="panel activity"><h2>Deployment history</h2>
      {history.isError && <LoadError error={history.error} retry={() => void history.refetch()} />}
      {history.isPending && <p role="status">Loading history…</p>}
      {history.data?.items.length === 0 && <p>No deployment attempts.</p>}
      <ul>{history.data?.items.map(d => <li key={d.id}>{d.state} · Revision {d.revision} · <code>{d.digest}</code>{d.containerId && d.state === 'active' && <> · <a href={'/containers/' + d.containerId}>Container</a></>}{d.state === 'retired' && <> · <button disabled={busy || pending} onClick={() => void previewRelease(record.revision, 'rollback', d.id)}>Preview rollback</button></>}</li>)}</ul>
      {history.data?.nextCursor && <button onClick={() => setCursor(history.data.nextCursor)}>Older deployments</button>}
      {cursor && <button onClick={() => setCursor('')}>Newest deployments</button>}
    </section>
  </>
}

function runtimeLabel(state?: string) {
  return state ? state[0].toUpperCase() + state.slice(1) : 'Checking runtime'
}

function ApplicationRuntimeDisclosure({ app, csrf }: { app: AppRecord; csrf: string }) {
  const [opened, setOpened] = useState(false)
  return <details onToggle={event => { if (event.currentTarget.open) setOpened(true) }}>
    <summary>Runtime controls</summary>
    {opened && <ApplicationRuntime app={app} csrf={csrf} compact />}
  </details>
}

function ApplicationRuntime({ app, csrf, compact }: { app: AppRecord; csrf: string; compact?: boolean }) {
  const id = app.containerId!
  const query = useQuery({ queryKey: ['container', id], queryFn: ({ signal }) => api<Container>('/containers/' + id, { signal }) })
  if (query.isPending) return <p role="status">Checking container…</p>
  if (query.isError) return <LoadError error={query.error} retry={() => void query.refetch()} />
  return <section className="panel">
    <ContainerActions container={query.data} csrf={csrf} appId={app.id} />
    {!compact && <details><summary>Logs and usage</summary>
      {query.data.state === 'running' && <ContainerStats id={id} />}
      <ContainerLogs id={id} />
    </details>}
  </section>
}

type DeletePreview = { name: string; expectedRevision: number; evidence: string; containers: Container[]; routes: string[] }

function DeleteApplication({ app, csrf, disabled }: { app: AppRecord; csrf: string; disabled: boolean }) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [plan, setPlan] = useState<DeletePreview>()
  const [confirmation, setConfirmation] = useState('')
  const [removeRoutes, setRemoveRoutes] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [job, setJob] = useState('')
  const [finished, setFinished] = useState(false)
  async function preview() {
    setBusy(true)
    setError('')
    setConfirmation('')
    setRemoveRoutes(false)
    try {
      setPlan(await api<DeletePreview>('/apps/' + app.id + '/delete-preview', mutation(csrf, 'POST')))
      dialog.current?.showModal()
    } catch (failure) { setError(errorMessage(failure)) }
    finally { setBusy(false) }
  }
  async function remove(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!plan || busy || confirmation !== app.name) return
    setBusy(true)
    setError('')
    try {
      const { jobId } = await api<JobAccepted>('/apps/' + app.id + '/delete', mutation(csrf, 'POST', {
        expectedRevision: plan.expectedRevision, evidence: plan.evidence, confirmName: confirmation, removeRoutes,
      }, crypto.randomUUID()))
      setJob(jobId)
      setFinished(false)
      dialog.current?.close()
    } catch (failure) { setError(errorMessage(failure)) }
    finally { setBusy(false) }
  }
  return <section className="activity">
    <button className="danger" disabled={disabled || busy || (!!job && !finished)} onClick={() => void preview()}>Delete application</button>
    {job && <JobStatus id={job} invalidate={() => setFinished(true)} onSuccess={() => window.location.assign('/apps')} />}
    {error && <p role="alert">{error}</p>}
    <dialog ref={dialog} aria-label="Delete application">
      {plan && <form className="settings-form" onSubmit={e => void remove(e)}>
        <h2>Delete {plan.name}</h2>
        <p>Removes deployment containers, configuration, application secrets and deployment history. Images, named volumes, bind-mounted files and external routes are preserved.</p>
        <p>{plan.containers.length ? 'Containers to remove' : 'No deployment containers remain'}</p>
        <ul>{plan.containers.map(c => <li key={c.id}>{c.name} · {c.state} · {c.image}</li>)}</ul>
        {plan.routes.length > 0 && <label><input type="checkbox" checked={removeRoutes} onChange={e => setRemoveRoutes(e.target.checked)} /> Remove managed Caddy routes for {plan.routes.join(', ')}</label>}
        <label>Type {plan.name} to confirm<input required value={confirmation} onChange={e => setConfirmation(e.target.value)} /></label>
        <div className="controls"><button className="danger" disabled={busy || confirmation !== plan.name || (plan.routes.length > 0 && !removeRoutes)}>Confirm application deletion</button>
          <button type="button" disabled={busy} onClick={() => dialog.current?.close()}>Cancel</button></div>
        {error && <p role="alert">{error}</p>}
      </form>}
    </dialog>
  </section>
}
