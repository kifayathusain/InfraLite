import { useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from './api'
import { JobStatus, type JobAccepted } from './ContainerActions'
import { LoadError } from './display'

type Revision = { id: string; state: string; message: string; createdAt: string; certificates: Record<string, string> }
export function ProxyRevisions({ csrf, applyConfigured }: { csrf: string; applyConfigured: boolean }) {
  const client = useQueryClient()
  const [cursor, setCursor] = useState('')
  const [selected, setSelected] = useState('')
  const [job, setJob] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [pending, setPending] = useState(false)
  const query = useQuery({ queryKey: ['proxy-revisions', cursor], queryFn: ({ signal }) => api<{items: Revision[]; nextCursor: string}>('/proxy/revisions?cursor=' + cursor, { signal }) })
  async function restore(id: string) {
    setError('')
    setBusy(true)
    try {
      const result = await api<JobAccepted>('/proxy/revisions/' + id + '/restore', {
        method: 'POST', headers: { 'X-CSRF-Token': csrf, 'Idempotency-Key': crypto.randomUUID() }, body: JSON.stringify({ confirm: true }),
      })
      setSelected('')
      setJob(result.jobId)
      setPending(true)
    } catch (failure) { setError(errorMessage(failure)) } finally { setBusy(false) }
  }
  return <section className="panel activity"><h2>Caddy revisions</h2>
    {query.isPending && <p role="status">Loading revisions…</p>}
    {query.isError && <LoadError error={query.error} retry={() => void query.refetch()} />}
    {query.data?.items.length === 0 && <p>No Caddy changes recorded.</p>}
    <ul>{query.data?.items.map(item => <li key={item.id}>
      <strong>{item.state.replaceAll('_', ' ')}</strong> · {new Date(item.createdAt).toLocaleString()}
      <p>{item.message}</p>
      {Object.entries(item.certificates).map(([host, status]) => <p key={host}>{host} · Certificate {status}</p>)}
      {applyConfigured && item.state === 'applied' && (selected === item.id ? <div className="controls">
        <button disabled={busy || pending} onClick={() => void restore(item.id)}>Confirm restore</button>
        <button onClick={() => setSelected('')}>Cancel</button>
      </div> : <button disabled={busy || pending} onClick={() => setSelected(item.id)}>Restore previous files</button>)}
    </li>)}</ul>
    {query.data?.nextCursor && <button onClick={() => setCursor(query.data.nextCursor)}>Older revisions</button>}
    {cursor && <button onClick={() => setCursor('')}>Newest revisions</button>}
    {error && <p role="alert">{error}</p>}
    {job && <JobStatus id={job} invalidate={() => {
      setPending(false)
      void client.invalidateQueries({ queryKey: ['proxy'] })
      void client.invalidateQueries({ queryKey: ['proxy-managed'] })
      void client.invalidateQueries({ queryKey: ['proxy-revisions'] })
    }} />}
  </section>
}
