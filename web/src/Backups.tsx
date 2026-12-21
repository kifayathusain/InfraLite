import { useState, type FormEvent } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from './api'
import { JobStatus, type JobAccepted } from './ContainerActions'
import { LoadError } from './display'
import type { Instance } from './Postgres'

type Backup = { id: string; instanceId: string; database: string; bytes: number; checksum: string; verification: string; format?: string; sourceVersion: string; createdAt: string; localExpired?: boolean; remoteDestination?: string; remoteGeneration?: string; pendingDestination?: string }
type Schedule = { id: string; database: string; zone: string; nextRun: string; enabled: boolean; localDays: number; cloudDays: number; destinationId?: string }
type Destination = { id: string; bucket: string; prefix: string }
type SetManifest = { id: string; backupId: string; consistency: string; artifacts: { name: string; bytes: number }[] }
type Listing<T> = { items: T[]; nextCursor: string }

export function BackupsPage({ csrf }: { csrf: string }) {
  const client = useQueryClient()
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [job, setJob] = useState('')
  const [busy, setBusy] = useState(false)
  const [instance, setInstance] = useState('')
  const [backup, setBackup] = useState('')
  const [destination, setDestination] = useState('')
  const [cursor, setCursor] = useState('')
  const instances = useQuery({ queryKey: ['recovery', 'instances'], queryFn: () => api<Listing<Instance>>('/instances') })
  const databases = useQuery({ queryKey: ['recovery', 'databases', instance], queryFn: () => api<Listing<{name: string}>>('/instances/' + instance + '/databases'), enabled: !!instance })
  const backups = useQuery({ queryKey: ['recovery', 'backups', cursor], queryFn: () => api<Listing<Backup>>('/backups?cursor=' + encodeURIComponent(cursor)) })
  const schedules = useQuery({ queryKey: ['recovery', 'schedules'], queryFn: () => api<Listing<Schedule>>('/schedules') })
  const destinations = useQuery({ queryKey: ['recovery', 'destinations'], queryFn: () => api<Listing<Destination>>('/destinations') })
  const sets = useQuery({ queryKey: ['recovery', 'sets'], queryFn: () => api<Listing<SetManifest>>('/backup-sets') })
  function invalidate() { void client.invalidateQueries({ queryKey: ['recovery'] }) }
  async function send(path: string, value: unknown, queued = true) {
    setBusy(true); setError(''); setNotice('')
    try {
      const result = await api<JobAccepted>(path, { method: 'POST', headers: { 'X-CSRF-Token': csrf, 'Idempotency-Key': crypto.randomUUID() }, body: JSON.stringify(value) })
      if (queued) setJob(result.jobId)
      else { setNotice('Saved or connection checked.'); invalidate() }
    } catch (failure) { setError(errorMessage(failure)) }
    finally { setBusy(false) }
  }
  async function importArchive(e: FormEvent<HTMLFormElement>) {
    const f = fields(e); const file = f.get('file')
    if (!(file instanceof File) || file.size === 0 || file.size > 128 * 1024 * 1024) { setError('Select an archive up to 128 MiB.'); return }
    setBusy(true); setError(''); setNotice('')
    try {
      await api<Backup>('/backups/import', { method: 'POST', headers: { 'Content-Type': 'application/octet-stream', 'X-CSRF-Token': csrf, 'X-Backup-Instance': String(f.get('instance')), 'X-Backup-Database': String(f.get('database')), 'X-Backup-SHA256': String(f.get('checksum')).trim().toLowerCase(), 'X-Confirm-Trusted-Archive': 'yes' }, body: file })
      setNotice('Trusted archive imported and checked.'); invalidate()
    } catch (failure) { setError(errorMessage(failure)) } finally { setBusy(false) }
  }
  function fields(e: FormEvent<HTMLFormElement>) { e.preventDefault(); return new FormData(e.currentTarget) }
  const instanceOptions = instances.data?.items.map(i => <option key={i.id} value={i.id}>{i.name}</option>)
  const databaseBackups = (backups.data?.items ?? []).filter(b => b.format !== 'pg-globals-sql-aesgcm-v1')
  const backupOption = (b: Backup) => <option key={b.id} value={b.id}>{b.database} — {new Date(b.createdAt).toLocaleString()}{b.localExpired ? ' (cloud only)' : ''}</option>
  const localBackupOptions = databaseBackups.filter(b => !b.localExpired).map(backupOption)
  const uploadChoices = databaseBackups.filter(b => !b.localExpired && !b.remoteDestination)
  const pendingDestination = uploadChoices.find(b => b.id === backup)?.pendingDestination
  const uploadDestination = pendingDestination ?? destination
  return <>
    <h1>Backup &amp; recovery</h1>
    {error && <p role="alert">{error}</p>}{notice && <p role="status">{notice}</p>}
    {job && <JobStatus id={job} invalidate={invalidate} />}
    <section className="panel activity">
      <h2>Manual database backup</h2>
      <p>Custom-format PostgreSQL archive. Archive validation is not a tested restore.</p>
      {instances.isPending && <p role="status">Loading instances.</p>}
      {instances.isError && <LoadError error={instances.error} retry={() => void instances.refetch()} />}
      {instances.data?.items.length === 0 && <p>Register a PostgreSQL instance first.</p>}
      <form onSubmit={e => { const f = fields(e); void send('/backups', { instanceId: instance, database: f.get('database'), ...(f.get('encrypt') === 'on' ? { encrypt: true } : {}) }) }}>
        <label>PostgreSQL instance<select value={instance} onChange={e => setInstance(e.target.value)} required><option value="">Select instance</option>{instanceOptions}</select></label>
        <label>Database<select name="database" disabled={!instance || databases.isPending} required><option value="">Select database</option>{databases.data?.items.map(d => <option key={d.name}>{d.name}</option>)}</select></label>
        {databases.isError && <LoadError error={databases.error} retry={() => void databases.refetch()} />}
        <label><input type="checkbox" name="encrypt" /> Encrypt archive (up to 32 MiB)</label>
        <button disabled={busy || !instance}>Create backup</button>
      </form>
    </section>
    <section className="panel activity"><h2>Cluster globals export</h2>
      <p>Exports roles and tablespaces without role passwords, encrypted separately. Manual recovery only.</p>
      <button disabled={busy || !instance} onClick={() => void send('/backups', { instanceId: instance, database: '', globals: true })}>Export globals for selected instance</button>
    </section>
    <section className="panel activity"><h2>Backup history</h2>
      {backups.isPending && <p role="status">Loading backups.</p>}
      {backups.isError && <LoadError error={backups.error} retry={() => void backups.refetch()} />}
      {backups.data?.items.length === 0 && <p>No completed backups.</p>}
      <ul>{backups.data?.items.map(b => <li key={b.id}>
        <strong>{b.database}</strong> · {new Date(b.createdAt).toLocaleString()} · {b.bytes.toLocaleString()} bytes · {b.verification.replaceAll('_', ' ')} · PostgreSQL {b.sourceVersion}
        <details><summary>Checksum</summary><code>{b.checksum}</code></details>
        {b.remoteGeneration && <p>Cloud generation: {b.remoteGeneration}</p>}
        {b.pendingDestination && <p>Cloud upload pending. Retry from Google Cloud Storage.</p>}
        {b.localExpired ? <p>Local copy expired. Restore from the recorded cloud copy.</p> : <>
          <a href={'/api/v1/backups/' + b.id + '/download'}>Download archive</a>{' '}
          <button disabled={busy} onClick={() => void send('/backups/' + b.id + '/verify', {})}>Verify archive</button>
          {b.remoteGeneration && <form onSubmit={e => { const f = fields(e); void send('/backups/' + b.id + '/cloud-delete', { confirmId: f.get('confirm'), generation: b.remoteGeneration }) }}><label>Type backup ID to delete remote copy: <code>{b.id}</code><input name="confirm" required /></label><button disabled={busy}>Delete remote copy</button></form>}
        </>}
      </li>)}</ul>
      {backups.data?.nextCursor && <button onClick={() => setCursor(backups.data.nextCursor)}>Next page</button>}{cursor && <button onClick={() => setCursor('')}>First page</button>}
    </section>
    <section className="panel activity"><h2>Daily schedules</h2>
      <form onSubmit={e => { const f = fields(e); const [hour, minute] = String(f.get('time')).split(':').map(Number); void send('/schedules', { instanceId: f.get('instance'), database: f.get('database'), zone: f.get('zone'), hour, minute, localDays: Number(f.get('local')), cloudDays: Number(f.get('cloud')), destinationId: f.get('destination'), encrypt: f.get('encrypt') === 'on', enabled: f.get('enabled') === 'on' }, false) }}>
        <label>Instance<select name="instance" required><option value="">Select instance</option>{instanceOptions}</select></label>
        <label>Database name<input name="database" required maxLength={63} /></label>
        <label>IANA time zone<input name="zone" defaultValue="Asia/Kolkata" required /></label>
        <label>Daily time<input type="time" name="time" defaultValue="02:00" required /></label>
        <label>Local retention days<input type="number" name="local" min={1} max={3650} defaultValue={7} required /></label>
        <label>Cloud retention days<input type="number" name="cloud" min={1} max={3650} defaultValue={30} required /></label>
        <label>Cloud destination<select name="destination"><option value="">Local only</option>{destinations.data?.items.map(d => <option value={d.id} key={d.id}>{d.bucket}/{d.prefix}</option>)}</select></label>
        <label><input type="checkbox" name="encrypt" /> Encrypt archive (up to 32 MiB)</label>
        <label><input type="checkbox" name="enabled" defaultChecked /> Enabled</label>
        <button disabled={busy}>Save schedule</button>
      </form>
      {schedules.isPending && <p role="status">Loading schedules.</p>}
      {schedules.isError && <LoadError error={schedules.error} retry={() => void schedules.refetch()} />}
      {schedules.data?.items.length === 0 && <p>No schedules.</p>}
      <ul>{schedules.data?.items.map(s => <li key={s.id}>{s.database} · {s.zone} · {s.enabled ? 'Next: ' + new Date(s.nextRun).toLocaleString() : 'Disabled'} · {s.localDays} local days{s.destinationId ? ' · ' + s.cloudDays + ' cloud days' : ''}</li>)}</ul>
    </section>
    <section className="panel activity"><h2>Google Cloud Storage</h2>
      <form onSubmit={e => { const f = fields(e); void send('/destinations', { bucket: f.get('bucket'), prefix: f.get('prefix') }, false) }}>
        <label>Bucket<input name="bucket" required /></label><label>Object prefix<input name="prefix" /></label>
        <button disabled={busy}>Add destination</button>
      </form>
      {destinations.isPending && <p role="status">Loading destinations.</p>}
      {destinations.isError && <LoadError error={destinations.error} retry={() => void destinations.refetch()} />}
      {destinations.data?.items.length === 0 && <p>No cloud destinations.</p>}
      <ul>{destinations.data?.items.map(d => <li key={d.id}>{d.bucket}/{d.prefix} <button disabled={busy} onClick={() => void send('/destinations/' + d.id + '/test', {}, false)}>Test connection</button></li>)}</ul>
      <form onSubmit={e => { e.preventDefault(); void send('/backups/' + backup + '/upload', { destinationId: uploadDestination }) }}>
        <label>Archive to upload<select value={backup} onChange={e => setBackup(e.target.value)} required><option value="">Select backup</option>{uploadChoices.map(backupOption)}</select></label>
        <label>Destination<select value={uploadDestination} onChange={e => setDestination(e.target.value)} disabled={!!pendingDestination} required><option value="">Select destination</option>{destinations.data?.items.map(d => <option value={d.id} key={d.id}>{d.bucket}/{d.prefix}</option>)}</select></label>
        <button disabled={busy || !uploadChoices.some(b => b.id === backup) || !uploadDestination}>{pendingDestination ? 'Retry upload' : 'Upload verified copy'}</button>
      </form>
    </section>
    <section className="panel activity"><h2>Import trusted archive</h2>
      <p>Only import PostgreSQL custom-format archives from a trusted source. Restoring an archive can execute database code. Maximum 128 MiB.</p>
      <form onSubmit={e => void importArchive(e)}>
        <label>Registered source instance<select name="instance" required><option value="">Select instance</option>{instanceOptions}</select></label>
        <label>Source database name<input name="database" required maxLength={63} /></label>
        <label>Expected SHA-256<input name="checksum" required pattern="[a-fA-F0-9]{64}" /></label>
        <label>Archive<input name="file" type="file" required /></label>
        <label><input type="checkbox" required /> I trust this archive and its database code</label>
        <button disabled={busy}>Import and verify</button>
      </form>
    </section>
    <section className="panel activity"><h2>Restore into a new database</h2>
      <p>Existing databases are never replaced. Original owners and grants are not applied. Restore from a trusted local archive or its recorded cloud generation.</p>
      <form onSubmit={e => { const f = fields(e); void send('/restores', { backupId: f.get('backup'), instanceId: f.get('instance'), database: f.get('database'), confirmName: f.get('confirm'), ...(f.get('cloud') === 'on' ? { useCloud: true } : {}) }) }}>
        <label>Backup<select name="backup" required><option value="">Select backup</option>{databaseBackups.map(backupOption)}</select></label>
        <label>Target instance<select name="instance" required><option value="">Select instance</option>{instanceOptions}</select></label>
        <label>New database name<input name="database" required maxLength={63} /></label>
        <label>Confirm new database name<input name="confirm" required maxLength={63} /></label>
        <label><input type="checkbox" name="cloud" /> Retrieve recorded cloud copy</label>
        <button disabled={busy}>Restore database</button>
      </form>
    </section>
    <section className="panel activity"><h2>Application backup sets</h2>
      <p>Combine a checked database archive with regular files from the approved root. File capture is crash-consistent; state snapshots exclude the recovery key.</p>
      <form onSubmit={e => { const f = fields(e); void send('/backup-sets', { backupId: f.get('backup'), files: String(f.get('files')).split('\n').map(p => p.trim()).filter(Boolean), includeState: f.get('state') === 'on' }) }}>
        <label>Database archive<select name="backup" required><option value="">Select backup</option>{localBackupOptions}</select></label>
        <label>Relative file paths (one per line)<textarea name="files" /></label>
        <label><input type="checkbox" name="state" /> Include consistent manager state</label>
        <button disabled={busy}>Create backup set</button>
      </form>
      {sets.isPending && <p role="status">Loading sets.</p>}
      {sets.isError && <LoadError error={sets.error} retry={() => void sets.refetch()} />}
      {sets.data?.items.length === 0 && <p>No backup sets.</p>}
      <ul>{sets.data?.items.map(s => <li key={s.id}>{s.consistency}<ul>{s.artifacts.map(a => <li key={a.name}>{a.name} ({a.bytes} bytes)</li>)}</ul><button disabled={busy} onClick={() => void send('/backup-sets/' + s.id + '/stage', {})}>Verify and stage files</button><form onSubmit={e => { const f = fields(e); void send('/backup-sets/' + s.id + '/restore', { instanceId: f.get('instance'), database: f.get('database'), confirmName: f.get('confirm') }) }}><label>Target instance<select name="instance" required><option value="">Select instance</option>{instanceOptions}</select></label><label>New database<input name="database" maxLength={63} required /></label><label>Confirm name<input name="confirm" maxLength={63} required /></label><button disabled={busy}>Stage files and restore new database</button></form></li>)}</ul>
    </section>
  </>
}







