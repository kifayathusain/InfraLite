import { type FormEvent, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from './api'
import { JobStatus, type JobAccepted } from './ContainerActions'
import { type Item, type Resource } from './resources'
import { bytes, LoadError } from './display'

type Kind = Exclude<Resource, 'containers'>
type Dependency = { id: string; name: string; state: string }
type ResourceView = Item & {
  scope?: string; created?: string; os?: string; architecture?: string; dependencies: Dependency[]
}
type Preview = ResourceView & {
  blockedReason?: string; confirmation?: string; loss: string; reclaimUpperBoundBytes: number | null
}
type Usage = { buildCacheBytes: number; reclaimableCacheBytes: number }

export function ResourceCreate({ kind, csrf }: { kind: 'images' | 'volumes'; csrf: string }) {
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [job, setJob] = useState('')
  const client = useQueryClient()
  const isImage = kind === 'images'
  const [resolved, setResolved] = useState('')
  const registryList = useQuery({ queryKey: ['registries', 'choices'], queryFn: ({ signal }) => api<{items: { id: string; name: string }[]}>('/registries?limit=200', { signal }), enabled: isImage && open })
  const label = isImage ? 'Pull image' : 'Create named volume'
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = event.currentTarget
    const data = new FormData(form)
    const value = data.get('name')
    const image = { reference: value, registryId: data.get('registryId') ?? '', pullPolicy: data.get('policy') ?? '' }
    setBusy(true)
    setError('')
    try {
      if (isImage && (event.nativeEvent as SubmitEvent).submitter?.getAttribute('value') === 'resolve') {
        const view = await api<{pinned: string; platform: string; source: string}>('/images/resolve', { method: 'POST', headers: { 'X-CSRF-Token': csrf }, body: JSON.stringify(image) })
        setResolved(view.pinned + ' · ' + view.platform + ' · ' + view.source)
        return
      }
      const result = await api<JobAccepted>(isImage ? '/images/resolved-pull' : '/volumes', {
        method: 'POST', headers: { 'X-CSRF-Token': csrf, 'Idempotency-Key': crypto.randomUUID() },
        body: JSON.stringify(isImage ? image : { name: value }),
      })
      setJob(result.jobId)
      form.reset()
    } catch (failure) { setError(errorMessage(failure)) }
    finally { setBusy(false) }
  }
  return <div className="controls">
    {!open && <button onClick={() => setOpen(true)}>{label}</button>}
    {open && <form className="panel settings-form" aria-label={label} onSubmit={submit}>
      <label>{isImage ? 'Docker Hub or GHCR image reference' : 'Volume name'}
        <input name="name" placeholder={isImage ? 'nginx:alpine' : 'app-data'} maxLength={isImage ? 255 : 96} required />
      </label>
      {isImage && <>
        <label>Registry credentials<select name="registryId"><option value="">Anonymous</option>{registryList.data?.items.map(r => <option value={r.id} key={r.id}>{r.name}</option>)}</select></label>
        <label>Pull policy<select name="policy"><option value="if-missing">Use local if available</option><option value="always">Check upstream</option><option value="never">Local only</option></select></label>
        <button disabled={busy} value="resolve">Check image</button>
        {resolved && <p role="status"><code>{resolved}</code></p>}
      </>}
      <div className="controls">
        <button disabled={busy}>{label}</button>
        <button type="button" onClick={() => setOpen(false)}>Close</button>
      </div>
      {error && <p role="alert">{error}</p>}
      {job && <JobStatus id={job} invalidate={() => { void client.invalidateQueries({ queryKey: ['inventory', kind] }) }} />}
    </form>}
  </div>
}

function Cleanup({ kind, item, csrf }: { kind: 'images' | 'volumes'; item: ResourceView; csrf: string }) {
  const [preview, setPreview] = useState<Preview>()
  const [confirmed, setConfirmed] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [job, setJob] = useState('')
  const client = useQueryClient()
  async function load() {
    setBusy(true)
    setError('')
    setConfirmed('')
    try {
      setPreview(await api<Preview>('/cleanup/preview', {
        method: 'POST', headers: { 'X-CSRF-Token': csrf }, body: JSON.stringify({ kind, id: item.id }),
      }))
    } catch (failure) { setError(errorMessage(failure)) }
    finally { setBusy(false) }
  }
  async function apply(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!preview?.confirmation) return
    setBusy(true)
    setError('')
    try {
      const result = await api<JobAccepted>('/cleanup/apply', {
        method: 'POST', headers: { 'X-CSRF-Token': csrf, 'Idempotency-Key': crypto.randomUUID() },
        body: JSON.stringify({ kind, id: item.id, confirmation: preview.confirmation, confirmVolume: confirmed }),
      })
      setJob(result.jobId)
      setPreview(undefined)
    } catch (failure) { setError(errorMessage(failure)); setPreview(undefined) }
    finally { setBusy(false) }
  }
  return <section className="panel activity"><h2>Cleanup</h2>
    <button disabled={busy} onClick={() => void load()}>Preview cleanup</button>
    {preview && <form onSubmit={apply} aria-label="Confirm cleanup" className="settings-form">
      <p><code>{preview.id}</code></p><p>{preview.loss}</p>
      {preview.blockedReason ? <p role="status">{preview.blockedReason}</p> : <>
        <p>Estimated space reclaimed: {preview.reclaimUpperBoundBytes === null ? 'Unavailable' : 'up to ' + bytes(preview.reclaimUpperBoundBytes)}</p>
        {kind === 'volumes' && <label>Type {item.name} to confirm permanent deletion
          <input value={confirmed} onChange={e => setConfirmed(e.target.value)} required />
        </label>}
        <button className="danger" disabled={busy || kind === 'volumes' && confirmed !== item.name}>
          {kind === 'volumes' ? 'Delete volume data' : 'Remove image'}
        </button>
      </>}
    </form>}
    {error && <p role="alert">{error}</p>}
    {job && <JobStatus id={job} invalidate={() => { void client.invalidateQueries({ queryKey: ['inventory', kind] }) }} />}
  </section>
}

export function ResourceDetail({ kind, id, csrf }: { kind: Kind; id: string; csrf: string }) {
  const query = useQuery({
    queryKey: ['resource', kind, id], queryFn: ({ signal }) => api<ResourceView>('/' + kind + '/' + encodeURIComponent(id), { signal }),
  })
  if (query.isPending) return <p role="status">Loading resource…</p>
  if (query.isError) return <LoadError error={query.error} retry={() => void query.refetch()} />
  const item = query.data
  return <>
    <a href={'/' + kind}>All {kind}</a>
    <h1>{item.name}</h1>
    <section className="panel"><h2>Details</h2><dl>
      <dt>ID</dt><dd><code>{item.id}</code></dd>
      {item.driver && <><dt>Driver</dt><dd>{item.driver}{item.scope ? ' · ' + item.scope : ''}</dd></>}
      {item.created && <><dt>Created</dt><dd>{item.created}</dd></>}
      {kind === 'images' && <>
        <dt>Tags</dt><dd>{item.tags?.length ? item.tags.join(', ') : 'Untagged'}</dd>
        <dt>Repository digests</dt><dd>{item.digests?.length ? <ul>{item.digests.map(digest => <li key={digest}><code>{digest}</code></li>)}</ul> : 'None'}</dd>
        <dt>Reported image size</dt><dd>{item.sizeBytes === undefined ? 'Unavailable' : bytes(item.sizeBytes)}</dd>
        {item.os && <><dt>Platform</dt><dd>{item.os}/{item.architecture}</dd></>}
      </>}
    </dl></section>
    <section className="panel activity"><h2>Dependent containers</h2>
      {item.dependencies.length ? <ul>{item.dependencies.map(container => <li key={container.id}><a href={'/containers/' + container.id}>{container.name}</a> · {container.state}</li>)}</ul> : <p>No dependent containers.</p>}
    </section>
    {kind !== 'networks' && <Cleanup kind={kind} item={item} csrf={csrf} />}
  </>
}

export function HousekeepingPage() {
  const query = useQuery({
    queryKey: ['cleanup-usage'], queryFn: ({ signal }) => api<Usage>('/cleanup/usage', { signal }), staleTime: 60_000,
  })
  return <>
    <h1>Housekeeping</h1>
    <section className="panel"><h2>Build cache</h2>
      {query.isPending && <p role="status">Measuring build cache…</p>}
      {query.isError && <LoadError error={query.error} retry={() => void query.refetch()} />}
      {query.data && <p>{bytes(query.data.buildCacheBytes)} used · {bytes(query.data.reclaimableCacheBytes)} reported reclaimable</p>}
      <p>Review build cache retention in Docker on the host.</p>
    </section>
    <section className="panel activity"><h2>Log rotation</h2>
      <p>Review the logging driver for containers that produce large logs. For Docker’s JSON logging driver, configure <code>max-size</code> and <code>max-file</code> when recreating the workload.</p>
    </section>
    <section className="panel activity"><h2>Resource cleanup</h2>
      <p>Open a specific resource to review dependent containers and preview reclaimable space.</p>
      <ul><li><a href="/images">Review images</a></li><li><a href="/volumes">Review named volumes</a></li></ul>
    </section>
  </>
}
