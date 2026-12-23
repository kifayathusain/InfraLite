import { type FormEvent, useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from './api'
import { invalidateContainerViews, JobStatus, type JobAccepted } from './ContainerActions'
import { LoadError } from './display'
import type { Collection, Container } from './resources'
import { mutation } from './Applications'

type Group = {
  id?: string; name: string; ownership: string; source?: string; revision?: number; createdLocally?: boolean
  containers?: { id: string; name: string; service: string; state: string }[]
  services?: { name: string; image: string; ports?: string[]; volumes?: string[]; environmentKeys?: string[] }[]
  observedRevision?: string
}
type GroupList = Collection<Group> & { approvedRoot:string; composeAvailable: boolean; rootConfigured: boolean; inventoryAvailable: boolean }

export function ComposePage({ csrf, id }: { csrf: string; id?: string }) {
  return id ? <Project id={id} csrf={csrf} /> : <Projects csrf={csrf} />
}
function Projects({ csrf }: { csrf: string }) {
  const [cursor, setCursor] = useState('')
  const [review,preview]=useState<Group>()
  const [mode, setMode] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const listing = useQuery({ queryKey: ['projects', cursor], queryFn: ({ signal }) => api<GroupList>('/projects?cursor=' + cursor, { signal }) })
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const data = new FormData(event.currentTarget)
    setBusy(true); setError('')
    try {
      const saved = await api<Group>(mode === 'import' ? '/projects/import' : '/projects', mutation(csrf, 'POST', { ...(mode==='import'?{preview:!review,observedRevision:review?.observedRevision}:{}), name: data.get('name'), source: data.get('source') ?? '', config: data.get('config') ?? '' }))
      if(mode==='import'&&!review){preview(saved);return}
      window.location.assign('/projects/' + saved.id)
    } catch (failure) { setError(errorMessage(failure)) } finally { setBusy(false) }
  }
  return <>
    <h1>Compose projects</h1>
    {listing.isPending && <p role="status">Loading Compose projects…</p>}
    {listing.isError && <LoadError error={listing.error} retry={() => void listing.refetch()} />}
    {listing.data && <>
      <p>Approved root · {listing.data.approvedRoot||'Mount the project directory and set INFRALITE_COMPOSE_ROOT to its absolute manager path.'} Use the compose image target for Docker CLI and plugin support.</p>
      {!listing.data.composeAvailable && <p role="status">Compose v2 is unavailable. Docker inventory remains available when the daemon is connected.</p>}
      {!listing.data.inventoryAvailable && <p role="status">Docker inventory is currently unavailable.</p>}
      {!listing.data.rootConfigured && <p>Set an approved Compose root to import or create projects.</p>}
      {listing.data.rootConfigured && <div className="controls"><button onClick={() => setMode('import')}>Import project</button><button onClick={() => setMode('create')}>Create project</button></div>}
      {listing.data.items.length === 0 && <p>No Compose projects found.</p>}
      <div className="card-grid">{listing.data.items.map(p => <section className="panel" id={p.name} key={p.name}>
        <h2>{p.id ? <a href={'/projects/' + p.id}>{p.name}</a> : p.name}</h2><p>{p.ownership}</p>
        <ul>{p.containers?.map(c => <li key={c.id}><a href={"/containers/"+c.id}>{c.service || c.name}</a> · {c.state}</li>)}</ul>
      </section>)}</div>
      {listing.data.nextCursor && <button onClick={() => setCursor(listing.data.nextCursor)}>Next projects</button>}
      {cursor && <button onClick={() => setCursor('')}>First page</button>}
    </>}
    {mode && <form className="panel settings-form" onSubmit={e => void submit(e)} key={mode} onChange={()=>preview(undefined)}>
      <h2>{mode === 'import' ? 'Import existing files' : 'Create a managed file'}</h2>
      <label>Project name<input name="name" required /></label>
      {mode === 'import' ? <label>Compose file relative to the configured root<input name="source" placeholder="example/compose.yaml" required /></label>
        : <label>Compose YAML<textarea name="config" rows={12} required /></label>}
      {review&&<section><h3>Review external project · {review.source}</h3><p>Import records the current identities. Files remain externally owned.</p>{review.services?.map(s=><p key={s.name}>{s.name} · {s.image} · {s.ports?.join(', ')}</p>)}</section>}
      <p>Only supported services, bridge networks, named volumes and loopback port mappings are accepted.</p>
      <div className="controls"><button disabled={busy}>{mode === 'import' ? review?'Confirm import':'Preview import' : 'Save project files'}</button><button type="button" onClick={() => {preview(undefined);setMode('')}}>Cancel</button></div>
      {error && <p role="alert">{error}</p>}
    </form>}
  </>
}
function Project({ csrf, id }: { csrf: string; id: string }) {
  const client = useQueryClient()
  const [error, setError] = useState('')
  const [message, setMessage] = useState('')
  const [busy, setBusy] = useState(false)
  const [pending, setPending] = useState(false)
  const [job, setJob] = useState('')
  const [service,select]=useState("")
  const [editing, setEditing] = useState(false)
  const [removal, setRemoval] = useState<{ container: Container; expectedRevision: number; confirmation: string; impact: string; routes?: { domain: string }[]; routesAvailable: boolean }>()
  const [confirmName, setConfirmName] = useState('')
  const removalDialog = useRef<HTMLDialogElement>(null)
  const path = '/projects/' + id
  const query = useQuery({ queryKey: ['project', id], queryFn: ({ signal }) => api<Group>(path + '/preview', { signal }) })
  async function run(task: () => Promise<void>) {
    setBusy(true); setError(''); setMessage('')
    try { await task() } catch (failure) { setError(errorMessage(failure)) } finally { setBusy(false) }
  }
  if (query.isPending) return <p role="status">Loading project preview…</p>
  if (query.isError) return <LoadError error={query.error} retry={() => void query.refetch()} />
  const view = query.data
  const expected = { expectedRevision: view.revision, observedRevision: view.observedRevision }
  return <>
    <a href="/projects">All Compose projects</a>
    <h1>{view.name}</h1>
    <section className="panel">
      <h2>Effective configuration</h2><p>{view.ownership} · Revision {view.revision} · <code>{view.source}</code></p>
      {view.services?.map(service => <section key={service.name}><h3>{service.name}</h3><p>{service.image}</p>
        {service.ports?.length ? <p>Ports {service.ports.join(', ')}</p> : null}
        {service.volumes?.length ? <p>Volumes {service.volumes.join(', ')}</p> : null}
        {service.environmentKeys?.length ? <p>Environment keys {service.environmentKeys.join(', ')}</p> : null}
      </section>)}
    </section>
    <section className="panel activity"><h2>Project actions</h2>
      <label>Target<select value={service} onChange={e=>select(e.target.value)}><option value="">Entire project</option>{view.services?.map(s=><option key={s.name}>{s.name}</option>)}</select></label>
      <p>Stop and restart interrupt {service||'all services'}. Applying configuration may recreate containers.</p>
      {view.ownership === 'drifted' ? <button disabled={busy || pending} onClick={() => void run(async () => {
        await api(path + '/refresh', mutation(csrf, 'POST', expected))
        await query.refetch()
        setMessage('Reviewed source and resource identities saved.')
      })}>Accept reviewed external changes</button> : <div className="controls">
        {(['up', 'start', 'stop', 'restart'] as const).map(action => <button key={action} disabled={busy || pending || (!!service&&action==='up')} onClick={() => void run(async () => {
          const accepted = await api<JobAccepted>(path + '/actions', mutation(csrf, 'POST', { action, service, expectedRevision: view.revision }, crypto.randomUUID()))
          setJob(accepted.jobId)
          setPending(true)
        })}>{action === 'up' ? 'Apply configuration' : action[0].toUpperCase() + action.slice(1)}</button>)}
        {view.createdLocally && <button disabled={busy || pending} onClick={() => setEditing(!editing)}>Edit managed file</button>}
      </div>}
      {view.ownership === 'managed' && !!view.containers?.length && <ul aria-label="Project containers">
        {view.containers.map(container => <li key={container.id}>
          <a href={'/containers/' + container.id}>{container.name}</a> · {container.state}
          <button disabled={busy || pending || !['exited', 'created', 'dead'].includes(container.state)} title="Stop the container before removal" onClick={() => void run(async () => {
            setRemoval(await api<NonNullable<typeof removal>>(path + '/remove-preview', mutation(csrf, 'POST', { containerId: container.id, expectedRevision: view.revision })))
            setConfirmName('')
            removalDialog.current?.showModal()
          })}>Preview removal</button>
        </li>)}
      </ul>}
      <dialog ref={removalDialog} aria-label="Remove Compose container">
        {removal && <form className="settings-form" onSubmit={e => {
          e.preventDefault()
          if (busy || pending || confirmName !== removal.container.name) return
          void run(async () => {
            const accepted = await api<JobAccepted>(path + '/remove', mutation(csrf, 'POST', {
              containerId: removal.container.id, expectedRevision: removal.expectedRevision, confirmation: removal.confirmation, confirmName,
            }, crypto.randomUUID()))
            setJob(accepted.jobId)
            setPending(true)
            removalDialog.current?.close()
          })
        }}>
          <h3>Remove {removal.container.name}</h3>
          <p>{view.name} / {removal.container.composeService}</p>
          <p>{removal.container.image} · {removal.container.state}</p>
          <p><code>{removal.container.id}</code></p>
          <p>{removal.impact}</p>
          {removal.routes?.length ? <p>Caddy routes preserved {removal.routes.map(route => route.domain).join(', ')}</p> : null}
          {!removal.routesAvailable && <p>Caddy association could not be checked.</p>}
          <p>Published ports {removal.container.ports?.join(', ') || 'None'}</p>
          <ul>{removal.container.mounts?.map(m => <li key={m.destination}>{m.name || m.type} · {m.destination}</li>)}</ul>
          <label>Type {removal.container.name} to confirm<input value={confirmName} onChange={e => setConfirmName(e.target.value)} required /></label>
          <div className="controls"><button disabled={busy || confirmName !== removal.container.name}>Remove stopped container</button><button type="button" onClick={() => removalDialog.current?.close()}>Cancel</button></div>
          {error && <p role="alert">{error}</p>}
        </form>}
      </dialog>
      {editing && view.ownership === 'managed' && <form className="settings-form" onSubmit={(e: FormEvent<HTMLFormElement>) => {
        e.preventDefault()
        const config = new FormData(e.currentTarget).get('config')
        void run(async () => {
          await api(path, mutation(csrf, 'PATCH', { ...expected, config }))
          await query.refetch()
          setEditing(false)
          setMessage('File saved. Review the effective configuration before applying it.')
        })
      }}>
        <label>Replacement Compose YAML<textarea name="config" rows={12} required /></label><button disabled={busy}>Save validated file</button>
      </form>}
      {job && <JobStatus id={job} invalidate={() => { setPending(false); void query.refetch(); void client.invalidateQueries({ queryKey: ['projects'] }); invalidateContainerViews(client) }} />}
      {message && <p role="status">{message}</p>}{error && <p role="alert">{error}</p>}
    </section>
  </>
}
