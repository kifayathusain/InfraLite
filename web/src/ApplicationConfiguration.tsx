import { ApplicationDomains, domainSettings } from './ApplicationDomains'
import { type FormEvent, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from './api'
import { LoadError } from './display'
import type { Collection, Item } from './resources'
import { mutation, type AppRecord, type Settings } from './Applications'

export type Variable = { name: string; value?: string; secretId?: string }
export type Storage = { type: string; source: string; target: string; readOnly?: boolean }
type Secret = { id: string; name: string }
type Review = { changes: string[]; requiresRecreation: boolean; downtime: boolean }

export function ApplicationConfiguration({ app, csrf }: { app: AppRecord; csrf: string }) {
  const client = useQueryClient()
  const [image, setImage] = useState(app.config.image)
  const [networkId, setNetworkId] = useState(app.config.networkId)
  const [duplicateName, setDuplicateName] = useState('')
  const [variables, setVariables] = useState(app.config.env ?? [])
  const [mounts, setMounts] = useState(app.config.mounts ?? [])
  const [review, setReview] = useState<Review>()
  const [staged, setStaged] = useState<Settings>()
  const [error, setError] = useState('')
  const [message, setMessage] = useState('')
  const [busy, setBusy] = useState(false)
  const path = '/apps/' + app.id
  const secrets = useQuery({ queryKey: ['app-secrets', app.id], queryFn: ({ signal }) => api<Collection<Secret>>(path + '/secrets', { signal }) })
  const volumes = useQuery({ queryKey: ['app-volumes'], queryFn: ({ signal }) => api<Collection<Item>>('/volumes?limit=200', { signal }) })
  const networks = useQuery({ queryKey: ['app-networks'], queryFn: ({ signal }) => api<Collection<Item>>('/networks?limit=200', { signal }) })
  function changeVariable(index: number, update: Partial<Variable>) {
    setVariables(old => old.map((v, i) => i === index ? { ...v, ...update } : v))
    setReview(undefined)
  }
  function changeMount(index: number, update: Partial<Storage>) {
    setMounts(old => old.map((m, i) => i === index ? { ...m, ...update } : m))
    setReview(undefined)
  }
  async function run(task: () => Promise<void>) {
    setBusy(true); setError(''); setMessage('')
    try { await task() } catch (failure) { setError(errorMessage(failure)) } finally { setBusy(false) }
  }
  function preview(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const data = new FormData(event.currentTarget)
    const next: Settings = {
      ...app.config, image, imageDigest: image === app.config.image ? app.config.imageDigest : undefined,
      networkId, env: variables, mounts, domains: domainSettings(data),
      internalPort: Number(data.get('port')), loopbackPort: Number(data.get('hostPort')),
      memoryBytes: Number(data.get('memory')) * 2 ** 20, nanoCpus: Math.round(Number(data.get('cpu')) * 1e9),
      restartPolicy: String(data.get('restart')), dockerHealth: data.get('dockerHealth') ? { path: String(data.get('dockerHealth')), timeoutSeconds: Number(data.get('dockerHealthTimeout')) || 5 } : undefined, health: { path: String(data.get('health')), timeoutSeconds: Number(data.get('timeout')) },
    }
    void run(async () => {
      setReview(await api<Review>(path + '/config-preview', mutation(csrf, 'POST', { expectedRevision: app.revision, config: next })))
      setStaged(next)
    })
  }
  function importDotenv(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = event.currentTarget
    const data = new FormData(form).get('dotenv')
    void run(async () => {
      const output = await api<Collection<Variable>>('/apps/env/import', mutation(csrf, 'POST', { data }))
      setVariables(old => [...old, ...output.items])
      setReview(undefined)
      form.reset()
    })
  }
  function createSecret(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = event.currentTarget
    const data = new FormData(form)
    const name = String(data.get('name'))
    const value = String(data.get('value'))
    form.reset()
    void run(async () => {
      await api(path + '/secrets', mutation(csrf, 'POST', { name, value }))
      await client.invalidateQueries({ queryKey: ['app-secrets', app.id] })
      setMessage('Secret saved. Select it in an environment row.')
    })
  }
  return <section className="panel activity">
    <h2>Application configuration</h2>
    {networks.isError && <LoadError error={networks.error} retry={() => void networks.refetch()} />}
    {secrets.isError && <LoadError error={secrets.error} retry={() => void secrets.refetch()} />}
    {volumes.isError && <LoadError error={volumes.error} retry={() => void volumes.refetch()} />}
    <details>
      <summary>Add application secret</summary>
      <form className="settings-form" onSubmit={createSecret}>
        <label>Secret label<input name="name" required /></label>
        <label>Secret value<input name="value" type="password" autoComplete="new-password" required /></label>
        <button disabled={busy}>Save secret</button>
      </form>
    </details>
    <details>
      <summary>Import dotenv as plain environment values</summary>
      <form className="settings-form" onSubmit={importDotenv}>
        <label>Dotenv content<textarea name="dotenv" rows={5} required /></label>
        <button disabled={busy}>Import variables</button>
      </form>
    </details>
    <form className="settings-form" onSubmit={preview} onChange={() => setReview(undefined)}>
      <label>Desired image reference<input value={image} onChange={e => { setImage(e.target.value); setReview(undefined) }} required /></label>
      <label>Bridge network<select value={networkId} onChange={e => setNetworkId(e.target.value)} required>
        {networks.data?.items.filter(n => n.driver === 'bridge' && n.name !== 'bridge').map(n => <option key={n.id} value={n.id}>{n.name}</option>)}
      </select></label>
      <label>Internal HTTP port<input name="port" type="number" min="1" max="65535" defaultValue={app.config.internalPort} required /></label>
      <label>Optional loopback port<input name="hostPort" type="number" min="1024" max="65535" defaultValue={app.config.loopbackPort || ''} /></label>
      <label>Restart policy<select name="restart" defaultValue={app.config.restartPolicy}><option value="no">No automatic restart</option><option value="unless-stopped">Unless stopped</option><option value="always">Always</option><option value="on-failure">On failure</option></select></label>
      <label>CPU cores<input name="cpu" type="number" step="0.01" min="0" max="256" defaultValue={app.config.nanoCpus ? app.config.nanoCpus / 1e9 : ''} /></label>
      <label>Memory MiB<input name="memory" type="number" min="6" max="1048576" defaultValue={app.config.memoryBytes ? app.config.memoryBytes / (2 ** 20) : ''} /></label>
      <label>Optional Docker health path (requires wget)<input name="dockerHealth" defaultValue={app.config.dockerHealth?.path} /></label>
      <label>Docker health timeout in seconds<input name="dockerHealthTimeout" type="number" min="1" max="30" defaultValue={app.config.dockerHealth?.timeoutSeconds || 5} /></label>
      <label>Optional readiness path<input name="health" defaultValue={app.config.health.path} /></label>
      <label>Readiness timeout in seconds<input name="timeout" type="number" min="1" max="60" defaultValue={app.config.health.timeoutSeconds || 10} /></label>
      <ApplicationDomains domains={app.config.domains} />
      {variables.map((v, index) => <fieldset key={index}>
        <legend>Variable {index + 1}</legend>
        <label>Name<input value={v.name} onChange={e => changeVariable(index, { name: e.target.value })} required /></label>
        <label>Source<select value={v.secretId ?? ''} onChange={e => changeVariable(index, { secretId: e.target.value || undefined, value: '' })}>
          <option value="">Plain value</option>{secrets.data?.items.map(s => <option key={s.id} value={s.id}>{s.name} · {s.id.slice(0, 8)}</option>)}
        </select></label>
        {v.secretId ? <p>Credential stored separately.</p> : <label>Value<input value={v.value ?? ''} onChange={e => changeVariable(index, { value: e.target.value })} /></label>}
        <button type="button" onClick={() => { setVariables(variables.filter((_, i) => i !== index)); setReview(undefined) }}>Remove variable</button>
      </fieldset>)}
      <button type="button" onClick={() => { setVariables([...variables, { name: '' }]); setReview(undefined) }}>Add variable</button>
      {mounts.map((m, index) => <fieldset key={index}>
        <legend>Mount {index + 1}</legend>
        <label>Mount type<select value={m.type} onChange={e => changeMount(index, { type: e.target.value, source: '', readOnly: e.target.value === 'bind' })}><option value="volume">Named volume</option><option value="bind">Read-only host path</option></select></label>
        {m.type === 'volume' ? <label>Volume<select value={m.source} onChange={e => changeMount(index, { source: e.target.value })} required>
          <option value="">Choose a volume</option>{volumes.data?.items.map(v => <option value={v.name} key={v.id}>{v.name}</option>)}
        </select></label> : <label>Approved host path<input value={m.source} required onChange={e => changeMount(index, { source: e.target.value })} /></label>}
        <label>Container path<input value={m.target} required onChange={e => changeMount(index, { target: e.target.value })} /></label>
        {m.type === 'volume' && <label><input type="checkbox" checked={m.readOnly ?? false} onChange={e => changeMount(index, { readOnly: e.target.checked })} /> Read only</label>}
        <button type="button" onClick={() => { setMounts(mounts.filter((_, i) => i !== index)); setReview(undefined) }}>Remove mount</button>
      </fieldset>)}
      <div className="controls"><button type="button" onClick={() => { setMounts([...mounts, { type: 'volume', source: '', target: '' }]); setReview(undefined) }}>Add mount</button><button disabled={busy || networks.isPending}>Preview changes</button></div>
    </form>
    {review && <div>
      {review.changes.length ? <ul>{review.changes.map(change => <li key={change}>{change}</li>)}</ul> : <p>No changes.</p>}
      {review.requiresRecreation && <p>Deploy the saved revision to recreate the workload. Named volumes are preserved.</p>}
      <button disabled={busy || !review.changes.length} onClick={() => void run(async () => {
        await api(path, mutation(csrf, 'PATCH', { expectedRevision: app.revision, config: staged }))
        await client.invalidateQueries({ queryKey: ['application', app.id] })
        setReview(undefined)
        setMessage('Configuration revision saved.')
      })}>Save configuration</button>
    </div>}
    <details>
      <summary>Duplicate application</summary>
      <form className="settings-form" onSubmit={event => {
        event.preventDefault()
        void run(async () => {
          const copy = await api<AppRecord>(path + '/duplicate', mutation(csrf, 'POST', { name: duplicateName, expectedRevision: app.revision }))
          window.location.assign('/apps/' + copy.id)
        })
      }}>
        <label>New application name<input value={duplicateName} onChange={e => setDuplicateName(e.target.value)} required /></label>
        <p>Supply fresh application secrets and writable mounts for the copy.</p>
        <button disabled={busy}>Duplicate application</button>
      </form>
    </details>
    {message && <p role="status">{message}</p>}
    {error && <p role="alert">{error}</p>}
  </section>
}
