import { ResourceCreate } from './Housekeeping'
import { ContainerActions, ContainerLogs, ContainerStats } from './ContainerActions'
import { useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { invalidateContainerViews, JobStatus, type JobAccepted } from './ContainerActions'
import { api,errorMessage } from './api'

import { bytes, LoadError } from './display'
import { inventoryPages, type Collection, type Container, type Resource } from './resources'
export function Detail({ id, csrf }: { id: string; csrf: string }) {
  const query = useQuery({ queryKey: ['container', id], queryFn: ({ signal }) => api<Container>('/containers/' + encodeURIComponent(id), { signal }) })
  if (query.isPending) return <p role="status">Loading container…</p>
  if (query.isError) return <LoadError error={query.error} retry={() => void query.refetch()} />
  const c = query.data
  return <>
    <a href="/containers">All containers</a>
    <h1>{c.name}</h1>
    <div className="panel">
      <dl>
        <dt>Container ID</dt><dd><code>{c.id}</code></dd>
        <dt>Image</dt><dd>{c.image}</dd>
        <dt>State</dt><dd>{c.state}</dd>
        <dt>Health</dt><dd>{c.health}</dd>
        <dt>Ownership</dt><dd>{c.ownership}</dd>
        {c.composeProject && <><dt>Compose service</dt><dd>{c.composeProject} / {c.composeService}</dd></>}
        <dt>Restart policy</dt><dd>{c.restartPolicy || 'no'}</dd>
        <dt>Mounts</dt><dd>{c.mounts?.length ? <ul>{c.mounts.map(m => <li key={m.destination}>{m.type} {m.name} → <code>{m.destination}</code> ({m.writable ? 'read/write' : 'read-only'})</li>)}</ul> : 'None'}</dd>
        <dt>Networks</dt><dd>{c.networkIds.length ? <ul>{c.networkIds.map(n => <li key={n}><code>{n}</code></li>)}</ul> : 'None'}</dd>
      </dl>
    </div>
    <ContainerActions container={c} csrf={csrf} />
    {c.state === 'running' && <ContainerStats id={c.id} />}
    <ContainerLogs id={c.id} />
  </>
}

export function Inventory({ kind, csrf }: { kind: Resource; csrf: string }) {
  const [search, setSearch] = useState('')
  const [sort, setSort] = useState('name')
  const [filters, setFilters] = useState({ state: '', ownership: '', health: '' })
  const [selected, setSelected] = useState<string[]>([])
  const [results, setResults] = useState<{ name: string; job?: string; error?: string }[]>([])
  const [busy, setBusy] = useState(false)
  const [cursors, setCursors] = useState([''])
  const cursor = cursors[cursors.length - 1]
  const client = useQueryClient()
  const isContainers = kind === 'containers'
  const query = useQuery({
    queryKey: ['inventory', kind, cursor, search, filters],
    queryFn: ({ signal }) => api<Collection<Container>>('/' + kind + '?' + new URLSearchParams({ cursor, ...(isContainers && { search, ...filters }) }), { signal }),
  })
  const rows = [...(query.data?.items ?? [])].sort((a, b) => {
    if (sort === 'cpu') return (b.usage?.cpuPercent ?? -1) - (a.usage?.cpuPercent ?? -1)
    if (sort === 'memory') return (b.usage?.memoryBytes ?? -1) - (a.usage?.memoryBytes ?? -1)
    return a.name.localeCompare(b.name)
  })
  function changePage(next: string[]) {
    setCursors(next)
    setSelected([])
  }
  async function bulk(action: string) {
    if (busy) return
    setBusy(true)
    setResults([])
    const items = rows.filter(item => selected.includes(item.id)).slice(0, 10)
    const checks = await Promise.allSettled(items.map(async item => {
      const fresh = await api<Container>('/containers/' + item.id)
      if (fresh.name !== item.name || fresh.state !== item.state || fresh.ownership !== item.ownership) {
        throw new Error('Container changed. Refresh and try again.')
      }
      return { id: item.id, expectedRevision: fresh.revision }
    }))
    const errors = checks.flatMap((result, index) => result.status === 'rejected' ? [{ name: items[index].name, error: errorMessage(result.reason) }] : [])
    const targets = checks.flatMap(result => result.status === 'fulfilled' ? [result.value] : [])
    try {
      if (targets.length === 0) setResults(errors)
      else {
        const response = await api<{ results: { id: string; jobId?: string; error?: string }[] }>('/containers/bulk-actions', {
          method: 'POST', headers: { 'X-CSRF-Token': csrf, 'Idempotency-Key': crypto.randomUUID() },
          body: JSON.stringify({ action, targets }),
        })
        setResults([...errors, ...response.results.map(result => ({ name: items.find(item => item.id === result.id)?.name ?? result.id, job: result.jobId, error: result.error }))])
      }
    } catch (failure) {
      setResults([...errors, ...targets.map(target => ({ name: items.find(item => item.id === target.id)?.name ?? target.id, error: errorMessage(failure) }))])
    }
    setSelected([])
    setBusy(false)
  }
  return <>
    <h1>{inventoryPages.find(page => page[0] === kind)?.[1]}</h1>
    {isContainers && <div className="controls inventory-toolbar">
      <a className="create" href="/apps?create=1">Create container</a>
      <button disabled={query.isFetching} onClick={() => void query.refetch()}>{query.isFetching ? 'Refreshing…' : 'Refresh'}</button>
      <label>Search containers<input type="search" value={search} onChange={e => { setSearch(e.target.value); changePage(['']) }} /></label>
      <label>Sort page<select value={sort} onChange={e => setSort(e.target.value)}>
        <option value="name">Name</option><option value="cpu">CPU</option><option value="memory">Memory</option>
      </select></label>
      {([
        ['state', ['running', 'exited', 'paused', 'created', 'restarting', 'removing', 'dead']],
        ['ownership', ['discovered', 'operator-controlled', 'managed', 'drifted', 'application', 'compose', 'self']],
        ['health', ['healthy', 'unhealthy', 'starting', 'none']],
      ] as const).map(([key, values]) => <label key={key}>{key[0].toUpperCase() + key.slice(1)}
        <select value={filters[key]} onChange={e => { setFilters({ ...filters, [key]: e.target.value }); changePage(['']) }}>
          <option value="">All</option>{values.map(value => <option key={value}>{value}</option>)}
        </select>
      </label>)}
    </div>}
    {isContainers && <div className="controls">
      <span>{selected.length}/10 selected</span>
      {['start', 'stop', 'restart'].map(action => <button key={action} disabled={busy || selected.length === 0} onClick={() => void bulk(action)}>{action[0].toUpperCase() + action.slice(1)} selected</button>)}
    </div>}
    {results.length > 0 && <ul aria-label="Bulk results">{results.map(result => <li key={result.name}>{result.name} {result.job ? <JobStatus id={result.job} invalidate={() => invalidateContainerViews(client)} /> : <span role="alert">{result.error}</span>}</li>)}</ul>}
    {(kind === 'images' || kind === 'volumes') && <ResourceCreate kind={kind} csrf={csrf} />}
    {query.isPending && <p role="status">Loading {kind}…</p>}
    {query.isError && <LoadError error={query.error} retry={() => void query.refetch()} />}
    {query.data && <>
      {rows.length === 0 ? <p>No {kind} found.</p> : <div className="panel table-wrap" tabIndex={0} role="region" aria-label={isContainers ? 'Container inventory' : kind}>
        <table>
          <thead><tr>{isContainers && <th scope="col">Select</th>}<th scope="col">Name</th>{isContainers ? <>
            <th scope="col">Image</th><th scope="col">Status</th><th scope="col">Health</th><th scope="col">CPU</th><th scope="col">Memory</th><th scope="col">Published ports</th><th scope="col">Uptime</th><th scope="col">Ownership</th><th scope="col">Actions</th>
          </> : <th scope="col">{kind === 'images' ? 'Image ID' : 'Driver'}</th>}</tr></thead>
          <tbody>{rows.map(item => <tr key={item.id}>
            {isContainers && <td><input type="checkbox" aria-label={'Select ' + item.name} disabled={busy || item.ownership === 'self' || selected.length >= 10 && !selected.includes(item.id)} checked={selected.includes(item.id)} onChange={e => setSelected(e.target.checked ? [...selected, item.id] : selected.filter(id => id !== item.id))} /></td>}
            <th scope="row"><a href={'/' + kind + '/' + encodeURIComponent(item.id)}>{item.name}</a></th>
            {isContainers ? <>
              <td>{item.image}</td><td>{item.state}</td><td>{item.health}</td>
              <td>{item.usage?.cpuPercent == null ? '—' : item.usage.cpuPercent.toFixed(1) + '%'}</td>
              <td>{item.usage ? bytes(item.usage.memoryBytes) : '—'}</td>
              <td>{item.ports?.filter(port => port.includes('→')).join(', ') || '—'}</td>
              <td>{item.status?.match(/^Up ([^(]+)/)?.[1]?.trim() || '—'}</td>
              <td>{item.ownership}{item.composeProject && <small>{item.composeProject}</small>}</td>
              <td><RowActions item={item} csrf={csrf} /></td>
            </> : <td>{kind === 'images' ? <code>{item.id}</code> : item.driver}</td>}
          </tr>)}</tbody>
        </table>
      </div>}
      {(cursors.length > 1 || query.data.nextCursor) && <div className="controls">
        <button disabled={cursors.length === 1} onClick={() => changePage(cursors.slice(0, -1))}>Previous</button>
        <button disabled={!query.data.nextCursor} onClick={() => changePage([...cursors, query.data.nextCursor])}>Next</button>
      </div>}
    </>}
  </>
}

async function operate(item: Container, action: string, csrf: string) {
  const path = '/containers/' + item.id
  const fresh = await api<Container>(path)
  if (fresh.id !== item.id || fresh.name !== item.name || fresh.state !== item.state) throw new Error('Container changed. Refresh and try again.')
  const reason = fresh.capabilities?.[action]
  if (reason) throw new Error(reason)
  const job = await api<JobAccepted>(path + '/actions', { method: 'POST',
    headers: { 'X-CSRF-Token': csrf, 'Idempotency-Key': crypto.randomUUID() },
    body: JSON.stringify({ action, expectedRevision: fresh.revision }),
  })
  return job.jobId
}

function RowActions({ item, csrf }: { item: Container; csrf: string }) {
  const [view, setView] = useState('')
  const [job, setJob] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const dialog = useRef<HTMLDialogElement>(null)
  const client = useQueryClient()
  const detail = useQuery({
    queryKey: ['container', item.id], enabled: view === 'manage',
    queryFn: ({ signal }) => api<Container>('/containers/' + item.id, { signal }),
  })
  function open(next: string) {
    setView(next)
    dialog.current?.showModal()
  }
  async function run(action: string) {
    if (busy) return
    setBusy(true)
    setError('')
    try { setJob(await operate(item, action, csrf)) }
    catch (failure) { setError(errorMessage(failure)); setBusy(false) }
  }
  const controlled = ['managed', 'operator-controlled', 'application'].includes(item.ownership) || !!item.projectId
  const reason = controlled ? '' : item.ownership === 'self' ? 'InfraLite is protected.' : 'Enable lifecycle control or import the Compose project.'
  const actions = item.state === 'running' ? [['stop', 'Stop', '■'], ['restart', 'Restart', '↻']] : ['created', 'exited'].includes(item.state) ? [['start', 'Start', '▶']] : []
  return <>
    <div className="controls row-actions">
      {actions.map(([action, label, icon]) => <button key={action} aria-label={label + ' ' + item.name} title={item.capabilities?.[action] || reason || label} aria-disabled={busy || !!(item.capabilities?.[action] || reason)} onClick={() => { if (!item.capabilities?.[action] && !reason) void run(action) }}>{icon}</button>)}
      <button aria-label={'View logs for ' + item.name} title="View logs" onClick={() => open('logs')}>☰</button>
      {['created', 'exited', 'dead'].includes(item.state) && <button aria-label={'Delete ' + item.name} title="Review removal" onClick={() => open('manage')}>Delete</button>}
      <button aria-label={'More actions for ' + item.name} title="More actions" onClick={() => open('manage')}>…</button>
    </div>
    {job && <JobStatus id={job} invalidate={() => { invalidateContainerViews(client); setBusy(false) }} />}
    {error && <p role="alert">{error}</p>}
    <dialog ref={dialog} aria-label={item.name + ' container actions'} onClose={event => { if (event.target === event.currentTarget && view !== 'manage') setView('') }}>
      <div className="controls"><button onClick={() => dialog.current?.close()}>Close</button><a href={'/containers/' + item.id}>Inspect</a>
        <button onClick={() => setView('logs')}>View logs</button>
        <button title="Statistics require a running container" disabled={item.state !== 'running'} onClick={() => setView('stats')}>Resource statistics</button>
        <button onClick={() => setView('manage')}>Lifecycle and ownership</button>
      </div>
      {view === 'logs' && <ContainerLogs id={item.id} />}
      {view === 'stats' && <ContainerStats id={item.id} />}
      {view === 'manage' && (detail.isPending ? <p role="status">Checking permissions…</p> : detail.isError ? <LoadError error={detail.error} retry={() => void detail.refetch()} /> : <ContainerActions container={detail.data} csrf={csrf} />)}
    </dialog>
  </>
}
