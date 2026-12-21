import { useState, type FormEvent } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from './api'
import { LoadError } from './display'
type Status = { totpEnabled: boolean; enrollmentAvailable: boolean; recoveryCodesRemaining: number; activeSessions: number }
type Audit = { id: string; action: string; target: string; outcome: string; createdAt: string }
export function SecurityPage({ csrf }: { csrf: string }) {
  const query = useQueryClient()
  const [enrollment, setEnrollment] = useState<{ secret: string; expiresAt: string }>()
  const [codes, setCodes] = useState<string[]>([])
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState('')
  const [filter, setFilter] = useState({ action: '', outcome: '', cursor: '' })
  const status = useQuery({ queryKey: ['security'], queryFn: () => api<Status>('/security') })
  const audit = useQuery({ queryKey: ['audit', filter], queryFn: () => api<{ items: Audit[]; nextCursor: string }>('/audit?' + new URLSearchParams(filter)) })
  async function submit(e: FormEvent<HTMLFormElement>, path: string) {
    e.preventDefault(); const form = e.currentTarget; const fields = new FormData(form)
    setError(''); setMessage(''); setBusy(true)
    const body = { password: fields.get('password'), code: String(fields.get('code') ?? '') }
    try {
      if (path.endsWith('begin')) {
        setCodes([]); setEnrollment(await api('/security/totp/begin', { method: 'POST', headers: { 'X-CSRF-Token': csrf }, body: JSON.stringify(body) }))
      } else if (path.endsWith('confirm')) {
        const data = await api<{ recoveryCodes: string[] }>(path, { method: 'POST', headers: { 'X-CSRF-Token': csrf }, body: JSON.stringify(body) })
        setCodes(data.recoveryCodes); setEnrollment(undefined); setMessage('Authenticator enabled.')
      } else {
        await api(path, { method: 'POST', headers: { 'X-CSRF-Token': csrf }, body: JSON.stringify(body) })
        setEnrollment(undefined); setCodes([]); setMessage(path.endsWith('disable') ? 'Authenticator disabled.' : 'Other sessions revoked.')
      }
      form.reset(); void query.invalidateQueries({ queryKey: ['security'] }); void query.invalidateQueries({ queryKey: ['audit'] })
    } catch (failure) { form.reset(); setError(errorMessage(failure)) }
    finally { setBusy(false) }
  }
  return <>
    <h1>Account security</h1>
    {error && <p role="alert">{error}</p>}{message && <p role="status">{message}</p>}
    <section className="panel activity"><h2>Authenticator</h2>
      {status.isPending && <p role="status">Loading security settings.</p>}
      {status.isError && <LoadError error={status.error} retry={() => void status.refetch()} />}
      {status.data && <>
        <p>Two-step verification: {status.data.totpEnabled ? 'Enabled' : 'Disabled'}</p>
        {status.data.totpEnabled ? <><p>{status.data.recoveryCodesRemaining} recovery codes remaining.</p>
          <form onSubmit={e => void submit(e, '/security/totp/disable')}>
            <label>Current password<input type="password" name="password" autoComplete="current-password" required /></label>
            <label>Authenticator or recovery code<input name="code" autoComplete="one-time-code" required /></label>
            <button disabled={busy} className="danger">Disable authenticator</button>
          </form></> : <>
          {!status.data.enrollmentAvailable && <p>A configured master key is required to enroll an authenticator.</p>}
          {!enrollment && <form onSubmit={e => void submit(e, '/security/totp/begin')}>
            <label>Current password<input name="password" type="password" autoComplete="current-password" required /></label>
            <button disabled={busy || !status.data.enrollmentAvailable}>Begin enrollment</button>
          </form>}
          {enrollment && <>
            <p>Add this secret to your authenticator as a time-based account (six digits, 30 seconds). Expires {new Date(enrollment.expiresAt).toLocaleTimeString()}.</p>
            <code>{enrollment.secret}</code>
            <form onSubmit={e => void submit(e, '/security/totp/confirm')}>
              <label>Current password<input type="password" name="password" autoComplete="current-password" required /></label>
              <label>Authenticator code<input name="code" inputMode="numeric" autoComplete="one-time-code" pattern="[0-9]{6}" required /></label>
              <button disabled={busy}>Confirm enrollment</button> <button type="button" onClick={() => setEnrollment(undefined)}>Cancel</button>
            </form>
          </>}
        </>}
      </>}
      {codes.length > 0 && <section aria-label="Recovery codes"><p>Save these one-time recovery codes privately now. They will not be shown again.</p><ul>{codes.map(code => <li key={code}><code>{code}</code></li>)}</ul><button onClick={() => setCodes([])}>Hide recovery codes</button></section>}
    </section>
    <section className="panel activity"><h2>Sessions</h2>
      {status.data && <p>{status.data.activeSessions} active session(s), including this one.</p>}
      <form onSubmit={e => void submit(e, '/security/sessions/revoke')}>
        <label>Current password<input type="password" name="password" required autoComplete="current-password" /></label>
        <button disabled={busy}>Revoke all other sessions</button>
      </form>
    </section>
    <section className="panel activity"><h2>Audit log</h2>
      <form onSubmit={e => { e.preventDefault(); const f = new FormData(e.currentTarget); setFilter({ action: String(f.get('action')), outcome: String(f.get('outcome')), cursor: '' }) }}>
        <label>Action contains<input name="action" maxLength={128} /></label>
        <label>Outcome<select name="outcome"><option value="">All</option><option>succeeded</option><option>failed</option><option>denied</option><option>cancelled</option><option>needs_review</option></select></label>
        <button>Search audit</button>
      </form>
      {audit.isPending && <p role="status">Loading audit.</p>}
      {audit.isError && <LoadError error={audit.error} retry={() => void audit.refetch()} />}
      {audit.data?.items.length === 0 && <p>No matching audit records.</p>}
      <div className="table-wrap"><table><thead><tr><th scope="col">Time</th><th scope="col">Action</th><th scope="col">Target</th><th scope="col">Outcome</th></tr></thead><tbody>{audit.data?.items.map(a => <tr key={a.id}><td>{new Date(a.createdAt).toLocaleString()}</td><td>{a.action}</td><td>{a.target}</td><td>{a.outcome}</td></tr>)}</tbody></table></div>
      {audit.data?.nextCursor && <button onClick={() => setFilter({ ...filter, cursor: audit.data.nextCursor })}>Next page</button>}
      {filter.cursor && <button onClick={() => setFilter({ ...filter, cursor: '' })}>First page</button>}
    </section>
  </>
}
