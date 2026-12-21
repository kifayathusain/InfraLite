import { ResourceCreate } from './Housekeeping'
import { ContainerActions, ContainerLogs, ContainerStats } from './ContainerActions'
import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { api } from './api'

import { LoadError } from './display'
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
        <dt>Mounts</dt><dd>{c.mounts.length ? <ul>{c.mounts.map(m => <li key={m.destination}>{m.type} {m.name} → <code>{m.destination}</code> ({m.writable ? 'read/write' : 'read-only'})</li>)}</ul> : 'None'}</dd>
        <dt>Networks</dt><dd>{c.networkIds.length ? <ul>{c.networkIds.map(n => <li key={n}><code>{n}</code></li>)}</ul> : 'None'}</dd>
      </dl>
    </div>
    <ContainerActions container={c} csrf={csrf} />
    {c.state === 'running' && <ContainerStats id={c.id} />}
    <ContainerLogs id={c.id} />
  </>
}

export function Inventory({ kind, csrf }: { kind: Resource; csrf: string }) {
  const title = inventoryPages.find(p => p[0] === kind)?.[1]
  const [cursors, setCursors] = useState([''])
  const cursor = cursors[cursors.length - 1]
  const query = useQuery({
    queryKey: ['inventory', kind, cursor],
    queryFn: ({ signal }) => api<Collection<Container>>('/' + kind + '?cursor=' + encodeURIComponent(cursor), { signal }),
  })
  return <>
    <h1>{title}</h1>
    {(kind === 'images' || kind === 'volumes') && <ResourceCreate kind={kind} csrf={csrf} />}
    {query.isPending && <p role="status">Loading {kind}…</p>}
    {query.isError && <LoadError error={query.error} retry={() => void query.refetch()} />}
    {query.data && <>
      {query.data.items.length === 0 ? <p>No {kind} found.</p> : <div className="panel table-wrap">
        <table>
          <thead><tr><th scope="col">Name</th>{kind === 'containers' ? <><th scope="col">Image</th><th scope="col">State</th><th scope="col">Health</th><th scope="col">Ownership</th></> : <th scope="col">{kind === 'images' ? 'Image ID' : 'Driver'}</th>}</tr></thead>
          <tbody>{query.data.items.map(item => <tr key={item.id}>
            <th scope="row"><a href={'/' + kind + '/' + encodeURIComponent(item.id)}>{item.name}</a></th>
            {kind === 'containers' ? <><td>{item.image}</td><td>{item.state}</td><td>{item.health}</td><td>{item.ownership}</td></> : <td>{kind === 'images' ? <code>{item.id}</code> : item.driver}</td>}
          </tr>)}</tbody>
        </table>
      </div>}
      {(cursors.length > 1 || query.data.nextCursor) && <div className="controls">
        <button disabled={cursors.length === 1} onClick={() => setCursors(cursors.slice(0, -1))}>Previous</button>
        <button disabled={!query.data.nextCursor} onClick={() => setCursors([...cursors, query.data.nextCursor])}>Next</button>
      </div>}
    </>}
  </>
}
