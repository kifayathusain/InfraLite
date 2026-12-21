import { ProxyRevisions } from './ProxyRevisions'
import { RouteEditor } from './RouteEditor'
import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { api } from './api'
import { LoadError } from './display'

type CaddyView = {
  available: boolean; readOnly: boolean; applyConfigured: boolean; version?: string
  target?: { name: string; config?: string; mountDestination?: string; networks: string[] }
  diagnostics: string[]; imports: string[]; sources: Record<string, string>
  routes: { addresses: string[]; source: string; extractable: boolean }[]
  adaptedHosts: string[]
}
export function ProxyPage({ csrf }: { csrf: string }) {
  const [logs, showLogs] = useState(false)
  const config = useQuery({ queryKey: ['proxy'], queryFn: ({ signal }) => api<CaddyView>('/proxy/routes', { signal }) })
  const activity = useQuery({ queryKey: ['proxy-logs'], queryFn: ({ signal }) => api<{items: {level: string; logger: string}[]}>('/proxy/logs', { signal }), enabled: logs && !!config.data?.available })
  return <>
    <h1>Caddy routes</h1>
    {config.isPending && <p role="status">Inspecting Caddy…</p>}
    {config.isError && <LoadError error={config.error} retry={() => void config.refetch()} />}
    {config.data && <>
      <section className="panel"><h2>Installation</h2>
        {config.data.target && <dl>
          <dt>Container</dt><dd>{config.data.target.name} {config.data.version}</dd>
          <dt>Source</dt><dd>{config.data.target.config || 'Running configuration'}</dd>
          <dt>Mount destination</dt><dd>{config.data.target.mountDestination || 'Unavailable'}</dd>
          <dt>Networks</dt><dd>{config.data.target.networks.join(', ') || 'None'}</dd>
        </dl>}
        <p>{config.data.readOnly ? 'Read-only access' : 'Configuration directory verified'}</p>
        {!!config.data.diagnostics.length && <ul>{config.data.diagnostics.map(d => <li key={d}>{d}</li>)}</ul>}
        <button onClick={() => void config.refetch()}>Refresh inspection</button>
      </section>
      <section className="panel activity"><h2>Observed routes</h2>
        {config.data.routes.length ? <ul>{config.data.routes.map((route, index) => <li key={index}>{route.addresses.join(', ')} · {route.source}</li>)}</ul> : <p>No Caddyfile sites available.</p>}
        <p>Adapted hosts {config.data.adaptedHosts.join(', ') || 'unavailable'}</p>
        <p>Certificate status unknown</p>
      </section>
      {!config.data.readOnly && <RouteEditor csrf={csrf} observed={config.data.routes} applyConfigured={config.data.applyConfigured} />}
      {config.data.available && <ProxyRevisions csrf={csrf} applyConfigured={config.data.applyConfigured} />}
      {Object.entries(config.data.sources).map(([file, source]) => <details className="panel activity" key={file}>
        <summary>Redacted source for {file}</summary><pre>{source}</pre>
      </details>)}
      {config.data.available && <section className="panel activity"><h2>Sanitized Caddy log events</h2>
        <button onClick={() => showLogs(true)}>Load log events</button>
        {logs && activity.isPending && <p role="status">Loading events…</p>}
        {activity.isError && <LoadError error={activity.error} retry={() => void activity.refetch()} />}
        {activity.data && (activity.data.items.length ? <ul>{activity.data.items.map((item, i) => <li key={i}>{item.level} · {item.logger}</li>)}</ul> : <p>No structured events in the recent log tail.</p>)}
      </section>}
    </>}
  </>
}
