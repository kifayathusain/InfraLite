import { RegistryTags } from './RegistryTags'
import { useState, type FormEvent } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from './api'
import { LoadError } from './display'
import type { Collection } from './resources'

type Registry = { id: string; name: string; host: string; credentialConfigured: boolean; revision: number }

export function Registries({ csrf }: { csrf: string }) {
  const client = useQueryClient()
  const [cursor, setCursor] = useState('')
  const [editing, setEditing] = useState<Registry>()
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [deleting, setDeleting] = useState('')
  const list = useQuery({ queryKey: ['registries', cursor], queryFn: ({ signal }) => api<Collection<Registry>>('/registries?cursor=' + cursor, { signal }) })
  async function perform(path: string, method: string, body?: unknown, revision?: number) {
    setError('')
    setMessage('')
    setBusy(true)
    try {
      await api(path, { method, headers: { 'X-CSRF-Token': csrf, ...(revision ? { 'If-Match': String(revision) } : {}) }, body: body === undefined ? undefined : JSON.stringify(body) })
      setMessage(path.endsWith('/test') ? 'Registry is reachable.' : 'Registry settings saved.')
      await client.invalidateQueries({ queryKey: ['registries'] })
      return true
    } catch (failure) { setError(errorMessage(failure)); return false }
    finally { setBusy(false) }
  }
  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = event.currentTarget
    const data = new FormData(form)
    const username = String(data.get('username') ?? '')
    const password = String(data.get('password') ?? '')
    const accepted = await perform(editing ? '/registries/' + editing.id : '/registries', editing ? 'PATCH' : 'POST', {
      name: data.get('name'), ...(editing ? { expectedRevision: editing.revision } : { host: data.get('host') }),
      ...(username || password ? { credentials: { username, password } } : {}),
      ...(data.get('clear') ? { clearCredentials: true } : {}),
    })
    const secretField = form.elements.namedItem('password') as HTMLInputElement
    secretField.value = ''
    if (accepted) { form.reset(); setEditing(undefined) }
  }
  return <>
    <h1>Registries</h1>
    {list.isPending && <p role="status">Loading registries…</p>}
    {list.isError && <LoadError error={list.error} retry={() => void list.refetch()} />}
    {list.data?.items.length === 0 && <p>No registries configured.</p>}
    <div className="card-grid">{list.data?.items.map(r => <section className="panel" key={r.id}>
      <h2>{r.name}</h2><p>{r.host} · {r.credentialConfigured ? 'Credentials configured' : 'Anonymous'}</p>
      <div className="controls">
        <button disabled={busy} onClick={() => setEditing(r)}>Edit {r.name}</button>
        <button disabled={busy} onClick={() => void perform('/registries/' + r.id + '/test', 'POST')}>Test {r.name}</button>
        {deleting === r.id ? <><button disabled={busy} onClick={() => void perform('/registries/' + r.id, 'DELETE', undefined, r.revision).then(ok => { if (ok) setDeleting('') })}>Confirm deletion</button><button onClick={() => setDeleting('')}>Cancel deletion</button></> : <button onClick={() => setDeleting(r.id)}>Delete {r.name}</button>}
      </div>
      <RegistryTags id={r.id} />
    </section>)}</div>
    {list.data?.nextCursor && <button onClick={() => setCursor(list.data.nextCursor)}>Next registries</button>}
    {cursor && <button onClick={() => setCursor('')}>First page</button>}
    <section className="panel activity">
      <h2>{editing ? 'Edit registry' : 'Add registry'}</h2>
      <form key={editing?.id ?? 'new'} className="settings-form" onSubmit={e => void save(e)}>
        <label>Name<input name="name" defaultValue={editing?.name} maxLength={100} required /></label>
        <label>Registry host<input name="host" defaultValue={editing?.host ?? 'docker.io'} readOnly={!!editing} required /></label>
        <label>Registry username<input name="username" autoComplete="off" /></label>
        <label>Registry token or password<input name="password" type="password" autoComplete="new-password" /></label>
        {editing?.credentialConfigured && <label><input name="clear" type="checkbox" /> Clear saved credentials</label>}
        <div className="controls"><button disabled={busy}>Save registry</button>{editing && <button type="button" onClick={() => setEditing(undefined)}>Cancel edit</button>}</div>
      </form>
      {message && <p role="status">{message}</p>}
      {error && <p role="alert">{error}</p>}
    </section>
  </>
}
