import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { api, errorMessage } from './api'
import { LoadError } from './display'
type Job = { id: string; operation: string; target: string; state: string; message: string; updatedAt: string }
export function JobsPage({ csrf }: { csrf: string }) {
  const [cursor, setCursor] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState('')
  const query = useQuery({ queryKey: ['job-history', cursor], queryFn: ({ signal }) => api<{ items: Job[]; nextCursor: string }>('/jobs?cursor=' + encodeURIComponent(cursor), { signal }), refetchInterval: q => q.state.data?.items.some(j => ['queued', 'running'].includes(j.state)) ? 1500 : 10000, refetchIntervalInBackground: false })
  async function cancel(id: string) {
    setBusy(id); setError('')
    try { await api('/jobs/' + id + '/cancel', { method: 'POST', headers: { 'X-CSRF-Token': csrf }, body: '{}' }); await query.refetch() }
    catch (failure) { setError(errorMessage(failure)) }
    finally { setBusy('') }
  }
  return <>
    <h1>Job activity</h1>
    {error && <p role="alert">{error}</p>}
    {query.isPending && <p role="status">Loading jobs.</p>}
    {query.isError && <LoadError error={query.error} retry={() => void query.refetch()} />}
    <p>Interrupted operations are not automatically repeated. Review jobs marked needs review before requesting a new operation.</p>
    {query.data?.items.length === 0 && <p>No jobs yet.</p>}
    <div className="panel table-wrap"><table><thead><tr><th scope="col">Operation</th><th scope="col">Target</th><th scope="col">State</th><th scope="col">Details</th><th scope="col">Updated</th><th scope="col">Actions</th></tr></thead><tbody>
      {query.data?.items.map(j => <tr id={j.id} key={j.id}><td>{j.operation}</td><td>{j.target}</td><td>{j.state.replaceAll('_', ' ')}</td><td>{j.message}</td><td>{new Date(j.updatedAt).toLocaleString()}</td><td>{j.state === 'queued' && <button disabled={busy === j.id} onClick={() => void cancel(j.id)}>Cancel queued job</button>}</td></tr>)}
    </tbody></table></div>
    {query.data?.nextCursor && <button onClick={() => setCursor(query.data.nextCursor)}>Next page</button>}{cursor && <button onClick={() => setCursor('')}>First page</button>}
  </>
}
