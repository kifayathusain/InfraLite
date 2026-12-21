import { useQuery } from '@tanstack/react-query'
import { api } from './api'
import { bytes, LoadError } from './display'

type Capacity = { used: number; total: number }
type OverviewData = {
  mode: string
  daemon: string
  managerUptimeSeconds: number
  host: {
    cpuPercent: number | null; ram: Capacity | null; disk: Capacity | null; uptimeSeconds: number | null
    network: { received: number; sent: number } | null
  }
  containers: { running: number; stopped: number; healthy: number; unhealthy: number; starting: number; unchecked: number } | null
  activity: { id: string; action: string; target: string; outcome: string; createdAt: string }[]
}

function capacity(value: Capacity | null) { return value ? bytes(value.used) + ' / ' + bytes(value.total) : 'Unavailable' }
function uptime(value: number | null) {
  if (value === null) return 'Unavailable'
  if (value < 60) return value + ' s'
  if (value < 3600) return Math.floor(value / 60) + ' min'
  return Math.floor(value / 3600) + ' h ' + Math.floor(value % 3600 / 60) + ' min'
}

export function Overview() {
  const query = useQuery({
    queryKey: ['overview'], queryFn: ({ signal }) => api<OverviewData>('/overview', { signal }),
    refetchInterval: 10_000, refetchIntervalInBackground: false,
  })
  return <>
    <h1>Overview</h1>
    {query.isPending && <p role="status">Loading overview…</p>}
    {query.isError && <LoadError error={query.error} retry={() => void query.refetch()} />}
    {query.data && (() => {
      const summary = query.data
      const { host, containers } = summary
      return <>
        <div className="card-grid">
          <section className="panel"><h2>Host</h2><dl>
            <dt>CPU</dt><dd>{host.cpuPercent == null ? 'Unavailable' : host.cpuPercent.toFixed(1) + '%'}</dd>
            <dt>RAM used</dt><dd>{capacity(host.ram)}</dd>
            <dt>State filesystem used</dt><dd>{capacity(host.disk)}</dd>
            <dt>Network totals</dt><dd>{host.network ? bytes(host.network.received) + ' received / ' + bytes(host.network.sent) + ' sent' : 'Unavailable'}</dd>
            <dt>Uptime</dt><dd>{uptime(host.uptimeSeconds)}</dd>
          </dl></section>
          <section className="panel"><h2>Docker daemon</h2><dl>
            <dt>Status</dt><dd>{summary.daemon === 'simulated' ? 'Demo fixture' : summary.daemon === 'available' ? 'Available' : 'Unavailable'}</dd>
            <dt>Manager uptime</dt><dd>{uptime(summary.managerUptimeSeconds)}</dd>
          </dl>{!containers && <p>Check the configured local socket and its permissions.</p>}</section>
          <section className="panel"><h2>Containers</h2>
            {containers ? <dl>
              <dt>State</dt><dd>{containers.running} active · {containers.stopped} inactive</dd>
              <dt>Health</dt><dd>{containers.healthy} healthy · {containers.unhealthy} unhealthy · {containers.starting} starting · {containers.unchecked} without a health check</dd>
            </dl> : <p>Unavailable</p>}
            <a href="/containers">View containers</a>
          </section>
        </div>
        <section className="panel activity"><h2>Recent activity</h2>{summary.activity.length === 0 ? <p>No activity yet.</p> : <ul>
          {summary.activity.map(item => <li key={item.id}><time dateTime={item.createdAt}>{new Date(item.createdAt).toLocaleString()}</time> · {item.action} · {item.target} · {item.outcome}</li>)}
        </ul>}</section>
      </>
    })()}
  </>
}
