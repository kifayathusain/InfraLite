import { useState, type FormEvent } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from './api'
import { JobStatus, type JobAccepted } from './ContainerActions'
import { LoadError } from './display'
import { instancePath, usePostgresAction, type InstanceDetail } from './Postgres'

export type Database = { name: string; owner: string; sizeBytes: number | null; sessions: number; managed: boolean; protected: boolean }
type DatabaseList = { items: Database[]; nextCursor: string }
type DropPreview = { database: Database; confirmation: string; expiresAt: string }

export function PostgresDatabases({ detail, csrf }: { detail: InstanceDetail; csrf: string }) {
  const id = detail.instance.id
  const path = instancePath(id) + '/databases'
  const [cursor, setCursor] = useState('')
  const [job, setJob] = useState('')
  const [ownerTarget, setOwnerTarget] = useState<Database>()
  const [drop, setDrop] = useState<DropPreview>()
  const [typed, setTyped] = useState('')
  const action = usePostgresAction(csrf)
  const query = useQueryClient()
  const result = useQuery({ queryKey: ['postgres', id, 'databases', cursor], queryFn: ({ signal }) => api<DatabaseList>(path + '?cursor=' + encodeURIComponent(cursor), { signal }) })
  async function enqueue(suffix: string, data: unknown) {
    const accepted = await action.send<JobAccepted>(path + suffix, data)
    if (accepted) {
      setJob(accepted.jobId)
      setDrop(undefined)
      setOwnerTarget(undefined)
    }
  }
  function submitCreate(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const values = new FormData(event.currentTarget)
    void enqueue('', { name: values.get('name'), owner: values.get('owner') })
  }
  return <section className="panel activity"><h2>Databases</h2>
    {result.isPending && <p role="status">Loading databases…</p>}
    {result.isError && <LoadError error={result.error} retry={() => void result.refetch()} />}
    {result.data?.items.length === 0 && <p>No databases found.</p>}
    {result.data && result.data.items.length > 0 && <table>
      <thead><tr><th scope="col">Database</th><th scope="col">Owner</th><th scope="col">Size</th><th scope="col">Clients</th><th scope="col">Actions</th></tr></thead>
      <tbody>{result.data.items.map(database => <tr key={database.name}>
        <th scope="row">{database.name}</th><td>{database.owner}</td><td>{database.sizeBytes?.toLocaleString() ?? 'Unavailable'}</td><td>{database.sessions}</td>
        <td>{database.protected ? 'Protected' : !database.managed ? 'External' : <>
          <button onClick={() => { setOwnerTarget(database); setDrop(undefined) }}>Change owner</button>
          <button disabled={action.busy || database.sessions > 0} onClick={async () => {
            setTyped('')
            setOwnerTarget(undefined)
            setDrop(await action.send<DropPreview>(path + '/drop-preview', { name: database.name }))
          }}>Preview deletion</button>
        </>}</td>
      </tr>)}</tbody>
    </table>}
    {result.data?.nextCursor && <button onClick={() => setCursor(result.data.nextCursor)}>Next databases</button>}
    {cursor && <button onClick={() => setCursor('')}>First databases</button>}
    {detail.capabilities.createDatabase && <form className="settings-form" onSubmit={submitCreate}>
      <label>New database name<input name="name" maxLength={63} required /></label>
      <label>Initial owner<input name="owner" placeholder="Current operator" maxLength={63} /></label>
      <button disabled={action.busy}>Create database</button>
    </form>}
    {ownerTarget && <form className="settings-form" onSubmit={event => {
      event.preventDefault()
      void enqueue('/owner', { name: ownerTarget.name, owner: new FormData(event.currentTarget).get('owner') })
    }}>
      <p>Current owner of {ownerTarget.name} is {ownerTarget.owner}.</p>
      <label>New owner<input name="owner" maxLength={63} required /></label>
      <button disabled={action.busy}>Save database owner</button>
      <button type="button" onClick={() => setOwnerTarget(undefined)}>Cancel owner change</button>
    </form>}
    {drop && <form className="settings-form" onSubmit={event => {
      event.preventDefault()
      void enqueue('/drop', { name: drop.database.name, confirmName: typed, confirmation: drop.confirmation })
    }}>
      <p>Drop {drop.database.name} and all its data. The database was owned by {drop.database.owner} and had no active clients at preview time.</p>
      <label>Type {drop.database.name} to confirm<input value={typed} onChange={event => setTyped(event.target.value)} required /></label>
      <button disabled={action.busy || typed !== drop.database.name}>Drop database</button>
      <button type="button" onClick={() => setDrop(undefined)}>Cancel deletion</button>
    </form>}
    {action.error && <p role="alert">{action.error}</p>}
    {job && <JobStatus id={job} invalidate={() => { void query.invalidateQueries({ queryKey: ['postgres', id] }) }} />}
  </section>
}
