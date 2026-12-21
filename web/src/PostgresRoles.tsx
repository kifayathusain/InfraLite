import { useState, type FormEvent } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from './api'
import { LoadError } from './display'
import { JobStatus, type JobAccepted } from './ContainerActions'
import { instancePath, usePostgresAction, type InstanceDetail } from './Postgres'

export type DatabaseRole = {
  name: string; login: boolean; managed: boolean; protected: boolean
  savedPassword: boolean; inherits: string[]; members: string[]
}
type Roles = { items: DatabaseRole[]; nextCursor: string }
type Impact = { role: DatabaseRole; sessions: number; dependencies: { database: string; kind: string; objects: number }[] }
type RoleDrop = { impact: Impact; confirmation: string }
type Access = {
  roleCanConnect: boolean; roleSchemaUsage: boolean; roleSchemaCreate: boolean;
  publicDatabase: string[]; publicSchema: string[]; publicObjects: string[]
  inherited: string[]; connectDatabases: string[]; preset?: string; schema?: string; creators: string[]
}
type AccessTarget = { role: string; database: string; schema: string }

export function PostgresRoles({ detail, csrf }: { detail: InstanceDetail; csrf: string }) {
  const id = detail.instance.id
  const path = instancePath(id)
  const [cursor, setCursor] = useState('')
  const [selected, setSelected] = useState<DatabaseRole>()
  const [preview, setPreview] = useState<RoleDrop>()
  const [typed, setTyped] = useState('')
  const [job, setJob] = useState('')
  const query = useQueryClient()
  const action = usePostgresAction(csrf)
  const roles = useQuery({ queryKey: ['postgres', id, 'roles', cursor], queryFn: ({ signal }) => api<Roles>(path + '/roles?cursor=' + encodeURIComponent(cursor), { signal }) })
  const impact = useQuery({
    queryKey: ['postgres', id, 'role-impact', selected?.name],
    queryFn: ({ signal }) => api<Impact>(path + '/roles/impact?name=' + encodeURIComponent(selected?.name ?? ''), { signal }),
    enabled: !!selected,
  })
  async function send(input: unknown) {
    const accepted = await action.send<JobAccepted>(path + '/roles', input)
    if (accepted) {
      setJob(accepted.jobId)
      setPreview(undefined)
    }
  }
  const role = impact.data?.role
  return <>
    <section className="panel activity"><h2>PostgreSQL roles</h2>
      {roles.isPending && <p role="status">Loading roles…</p>}
      {roles.isError && <LoadError error={roles.error} retry={() => void roles.refetch()} />}
      {roles.data?.items.length === 0 && <p>No roles found.</p>}
      <ul>{roles.data?.items.map(item => <li key={item.name}>
        <button onClick={() => { setSelected(item); setPreview(undefined) }}>Inspect {item.name}</button>
        {' · '}{item.login ? 'Login' : 'Group'} · {item.protected ? 'Protected' : item.managed ? 'Managed' : 'External'}
      </li>)}</ul>
      {roles.data?.nextCursor && <button onClick={() => setCursor(roles.data.nextCursor)}>Next roles</button>}
      {cursor && <button onClick={() => setCursor('')}>First roles</button>}
      {detail.capabilities.createRole && <form className="settings-form" onSubmit={event => {
        event.preventDefault()
        const fields = new FormData(event.currentTarget)
        void send({ action: 'create', name: fields.get('name'), login: fields.has('login') })
      }}>
        <label>New role name<input name="name" required maxLength={63} /></label>
        <label><input name="login" type="checkbox" defaultChecked /> Allow login with a generated password</label>
        <button disabled={action.busy}>Create role</button>
      </form>}
      {impact.isError && <LoadError error={impact.error} retry={() => void impact.refetch()} />}
      {selected && impact.isPending && <p role="status">Checking role dependencies…</p>}
      {impact.data && role && <section>
        <h3>{role.name}</h3>
        <p>Member of {role.inherits.join(', ') || 'no direct groups'}. Members {role.members.join(', ') || 'none'}.</p>
        <RoleDependencies impact={impact.data} />
        {role.managed && <>
          <button disabled={action.busy} onClick={() => void send({ action: 'login', name: role.name, login: !role.login })}>{role.login ? 'Disable login' : 'Enable login'}</button>
          {role.login && <button disabled={action.busy} onClick={() => void send({ action: 'rotate', name: role.name })}>Rotate password</button>}
          {!role.login && <form className="settings-form" onSubmit={event => {
            event.preventDefault()
            const fields = new FormData(event.currentTarget)
            void send({ action: fields.get('membership'), name: role.name, member: fields.get('member') })
          }}>
            <label>Managed member<input name="member" required /></label>
            <label>Membership<select name="membership"><option value="add-member">Grant membership</option><option value="remove-member">Revoke membership</option></select></label>
            <button disabled={action.busy}>Update membership</button>
          </form>}
          <button disabled={action.busy} onClick={async () => {
            setTyped('')
            setPreview(await action.send<RoleDrop>(path + '/roles/drop-preview', { name: role.name }))
          }}>Preview role deletion</button>
        </>}
        {preview && (preview.confirmation ? <form className="settings-form" onSubmit={event => {
          event.preventDefault()
          void send({ action: 'drop', name: preview.impact.role.name, confirmName: typed, confirmation: preview.confirmation })
        }}>
          <label>Type {preview.impact.role.name} to confirm role deletion<input value={typed} onChange={event => setTyped(event.target.value)} required /></label>
          <button disabled={action.busy || typed !== preview.impact.role.name}>Drop role</button>
          <button type="button" onClick={() => setPreview(undefined)}>Cancel role deletion</button>
        </form> : <p role="status">Role deletion is blocked by current dependencies, membership or active sessions.</p>)}
      </section>}
      {action.error && <p role="alert">{action.error}</p>}
      {job && <JobStatus id={job} invalidate={() => { void query.invalidateQueries({ queryKey: ['postgres', id] }) }} />}
    </section>
    <PostgresGrants id={id} csrf={csrf} />
  </>
}

function RoleDependencies({ impact }: { impact: Impact }) {
  const labels: Record<string, string> = { o: 'Owned objects', a: 'Privileges', i: 'Initial privileges', r: 'Row security policies', t: 'Tablespace references' }
  return <>
    <p>Active clients {impact.sessions}. {impact.dependencies.length === 0 && 'No catalog dependencies.'}</p>
    {impact.dependencies.length > 0 && <ul>{impact.dependencies.map(entry => <li key={entry.database + entry.kind}>{entry.database} · {labels[entry.kind] ?? 'Other references'} · {entry.objects}</li>)}</ul>}
  </>
}

function PostgresGrants({ id, csrf }: { id: string; csrf: string }) {
  const [target, setTarget] = useState<AccessTarget>()
  const [job, setJob] = useState('')
  const path = instancePath(id)
  const query = useQueryClient()
  const action = usePostgresAction(csrf)
  const access = useQuery({
    queryKey: ['postgres', id, 'access', target],
    queryFn: ({ signal }) => api<Access>(path + '/access?' + new URLSearchParams(target), { signal }),
    enabled: !!target,
  })
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const fields = new FormData(event.currentTarget)
    const values = { role: String(fields.get('role')), database: String(fields.get('database')), schema: String(fields.get('schema')) }
    const submitter = (event.nativeEvent as SubmitEvent).submitter
    if (!(submitter instanceof HTMLButtonElement) || submitter.value === 'inspect') {
      setTarget(values)
      if (target?.role === values.role && target.database === values.database && target.schema === values.schema) void access.refetch()
      return
    }
    const creators = String(fields.get('creators')).split(',').map(value => value.trim()).filter(Boolean)
    const item = await action.send<JobAccepted>(path + '/grants', { ...values, preset: fields.get('preset'), creators, revoke: submitter.value === 'revoke' })
    if (item) {
      setTarget(values)
      setJob(item.jobId)
    }
  }
  return <section className="panel activity"><h2>Database access presets</h2>
    <form className="settings-form" onSubmit={submit}>
      <label>Grantee role<input name="role" required /></label>
      <label>Target database<input name="database" required /></label>
      <label>Target schema<input name="schema" defaultValue="public" required /></label>
      <label>Access preset<select name="preset"><option value="app">Application</option><option value="read-only">Read-only</option><option value="migration">Migration</option><option value="backup">Backup reader</option><option value="owner">Database owner</option></select></label>
      <label>Additional future object creators<input name="creators" placeholder="Comma-separated role names" /></label>
      <div className="controls">
        <button type="submit" value="inspect">Inspect effective access</button>
        <button disabled={action.busy} type="submit" value="grant">Apply preset</button>
        <button disabled={action.busy} type="submit" value="revoke">Revoke preset</button>
      </div>
    </form>
    {access.isError && <LoadError error={access.error} retry={() => void access.refetch()} />}
    {target && access.isPending && <p role="status">Checking database access…</p>}
    {access.data && <dl>
      <dt>Effective access</dt><dd>Connect {access.data.roleCanConnect ? 'yes' : 'no'}, schema usage {access.data.roleSchemaUsage ? 'yes' : 'no'}, schema creation {access.data.roleSchemaCreate ? 'yes' : 'no'}</dd>
      <dt>PUBLIC access</dt><dd>Database {access.data.publicDatabase.join(', ') || 'none'}. Schema {access.data.publicSchema.join(', ') || 'none'}. Objects {access.data.publicObjects.join(', ') || 'none'}.</dd>
      <dt>Inherited roles</dt><dd>{access.data.inherited.join(', ') || 'None'}</dd>
      <dt>Databases with effective CONNECT</dt><dd>{access.data.connectDatabases.join(', ') || 'None'}</dd>
      <dt>Recorded preset and default creators</dt><dd>{access.data.preset ? access.data.preset + ' · ' + access.data.schema + ' · ' + access.data.creators.join(', ') : 'None'}</dd>
    </dl>}
    {action.error && <p role="alert">{action.error}</p>}
    {job && <JobStatus id={job} invalidate={() => { void query.invalidateQueries({ queryKey: ['postgres', id] }) }} />}
  </section>
}
