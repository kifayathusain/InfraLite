import { useEffect, useState, type FormEvent } from 'react'
import { api, errorMessage } from './api'
import { instancePath, type Instance } from './Postgres'

type Details = {
  endpoint: string; host: string; port: number; tls: string; tunnelTarget?: string
  credentialStatus: 'unknown' | 'hidden' | 'revealed'; pgAdmin?: string; formats: Record<string, string>
}

const formats = [
  ['uri', 'PostgreSQL URI'], ['sqlalchemy', 'SQLAlchemy'], ['jdbc', 'JDBC URL and Java properties'],
  ['npgsql', 'Npgsql'], ['node', 'Node pg config'], ['env', 'POSIX environment'],
]

export function PostgresConnections({ instance, csrf }: { instance: Instance; csrf: string }) {
  const [endpoint, setEndpoint] = useState(instance.privateName ? 'private' : 'registered')
  const [selected, setSelected] = useState('uri')
  const [result, setResult] = useState<Details>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [copied, setCopied] = useState(false)

  useEffect(() => {
    if (result?.credentialStatus !== 'revealed') return
    const timeout = window.setTimeout(() => setResult(undefined), 60_000)
    return () => window.clearTimeout(timeout)
  }, [result])

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = event.currentTarget
    const f = new FormData(form)
    const button = (event.nativeEvent as SubmitEvent).submitter
    const reveal = button instanceof HTMLButtonElement && button.value === 'reveal'
    setBusy(true)
    setError('')
    setCopied(false)
    try {
      setResult(await api<Details>(instancePath(instance.id) + '/connections', {
        method: 'POST', headers: { 'X-CSRF-Token': csrf }, body: JSON.stringify({
          role: f.get('role'), database: f.get('database'), endpoint,
          tunnelPort: endpoint === 'tunnel' ? Number(f.get('tunnelPort')) : 0,
          reveal, adminPassword: reveal ? f.get('adminPassword') : undefined,
        }),
      }))
    } catch (failure) { setError(errorMessage(failure)) }
    finally {
      const password = form.elements.namedItem('adminPassword')
      if (password instanceof HTMLInputElement) password.value = ''
      setBusy(false)
    }
  }

  return <section className="panel activity"><h2>Connection details</h2>
    <form className="settings-form" onSubmit={submit} onChange={event => {
      if (event.target.name !== 'adminPassword') {
        setResult(undefined)
        setCopied(false)
      }
    }}>
      <label>Database to connect to<input name="database" defaultValue={instance.maintenanceDatabase} required /></label>
      <label>Login role<input name="role" defaultValue={instance.username} required /></label>
      <label>Connection endpoint<select name="endpoint" value={endpoint} onChange={event => setEndpoint(event.target.value)}>
        {instance.privateName ? <option value="private">Private Docker network</option> : <option value="registered">Registered host</option>}
        <option value="tunnel">Existing SSH tunnel to loopback</option>
      </select></label>
      {endpoint === 'tunnel' && <label>Local forwarded port<input name="tunnelPort" type="number" min="1" max="65535" defaultValue={15432} required /></label>}
      <button type="submit" value="preview" disabled={busy}>Show connection formats</button>
      {result?.credentialStatus === 'hidden' && <>
        <label>Administrator password<input name="adminPassword" type="password" autoComplete="current-password" maxLength={256} /></label>
        <button type="submit" value="reveal" disabled={busy}>Reveal saved password in formats</button>
      </>}
    </form>
    {error && <p role="alert">{error}</p>}
    {result && <>
      <p>{result.endpoint === 'private' ? 'Private Docker endpoint' : result.endpoint === 'tunnel' ? 'Local tunnel endpoint' : 'Registered endpoint'} · {result.host}:{result.port}</p>
      {result.tunnelTarget && <p>Forward your local port to {result.tunnelTarget} from a host that can reach it. {result.tls === 'verify-full' && 'The forwarded connection still requires a certificate valid for the selected client hostname.'}</p>}
      {result.credentialStatus === 'unknown' && <p>This role has no saved password. Supply its existing password in your client.</p>}
      {result.credentialStatus === 'revealed' && <button onClick={() => { setResult(undefined); setCopied(false) }}>Hide revealed connection details</button>}
      <label>Client format<select value={selected} onChange={event => { setSelected(event.target.value); setCopied(false) }}>
        {formats.map(([key, title]) => <option key={key} value={key}>{title}</option>)}
      </select></label>
      <pre aria-label="Client connection format">{result.formats[selected]}</pre>
      <button onClick={async () => {
        try { await navigator.clipboard.writeText(result.formats[selected]); setCopied(true) }
        catch { setError('Clipboard access is unavailable. Select and copy the connection text.') }
      }}>Copy connection format</button>
      {copied && <p role="status">Connection format copied.</p>}
      {result.pgAdmin && <p><a href={result.pgAdmin} target="_blank" rel="noopener noreferrer">Open pgAdmin</a></p>}
    </>}
  </section>
}
