import { useQuery } from '@tanstack/react-query'
import { api } from './api'
import { bytes, LoadError } from './display'

type Capacity = { used: number; total: number }
type Consumer={id:string;name:string;health:string;stats:{cpuPercent:number|null;memoryBytes:number;sampledAt:string}|null}
type OverviewData = {
  consumers:Consumer[]
  history:OverviewData['host'][]
  mode: string
  engine?: { version: string; os: string; architecture: string }
  lastConnection?: string
  daemon: string
  managerUptimeSeconds: number
  host: { filesystems:Record<string,Capacity>|null; source:string; sample:string; errors:Record<string,string>|null; swap:Capacity|null; load:number|null;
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

function Trends({data}:{data:OverviewData}){
  const {host,history=[],consumers=[]}=data
  const prev=history.at(-2)
  const seconds=(Date.parse(host.sample)-Date.parse(prev?.sample??''))/1000
  function rate(k:'received'|'sent'){
    if(!prev?.network||!host.network||!(seconds>0&&seconds<=30)||host.network[k]<prev.network[k])return '—'
    return bytes(Math.round((host.network[k]-prev.network[k])/seconds))+'/s'
  }
  const age=Math.floor((Date.now()-Date.parse(host.sample))/1000)
  return <div className="card-grid">
    {host.source&&<section className="panel"><h2>Host trends</h2>
      <p>{age>30?'Stale or missing':age+' s old'} · ↓ {rate('received')} · ↑ {rate('sent')}</p>
      {['CPU','RAM'].map(label=><div key={label}>{label} · last {history.length} samples
        <div style={{display:'flex',height:54,alignItems:'end',gap:2}}>{history.map((m,i)=>{
          const v=label==='CPU'?m.cpuPercent:m.ram?.total?100*m.ram.used/m.ram.total:null
          const text=new Date(m.sample).toLocaleTimeString()+' '+(v==null?'gap':v.toFixed(1)+'%')
          return <span role="img" aria-label={text} title={text} key={i} style={{flex:1,height:v==null?0:Math.max(1,v)+'%',background:'currentColor'}}/>
        })}</div></div>)}
      {Object.entries(host.filesystems??{}).map(([p,c])=><p key={p}>{p} · {capacity(c)}</p>)}</section>}
    {(['cpuPercent','memoryBytes','unhealthy'] as const).map(k=>{
      const rows=k==='unhealthy'?consumers.filter(c=>c.health==='unhealthy'):consumers.filter(c=>c.stats?.[k]!=null).sort((a,b)=>Number(b.stats?.[k])-Number(a.stats?.[k])).slice(0,5)
      return <section className="panel" key={k}><h2>{k==='unhealthy'?'Unhealthy':k==='cpuPercent'?'Top CPU':'Top RAM'}</h2>
        {!rows.length&&<p>No matching samples</p>}
        {rows.map(c=><p key={c.id}><a href={'/containers/'+c.id}>{c.name}</a> {k==='unhealthy'?'':k==='cpuPercent'?c.stats?.cpuPercent?.toFixed(1)+'%':bytes(c.stats!.memoryBytes)} <small>{c.stats&&new Date(c.stats.sampledAt).toLocaleTimeString()}</small></p>)}</section>
    })}
  </div>
}
export function Overview() {
  const query = useQuery({
    queryKey: ['overview'], queryFn: ({ signal }) => api<OverviewData>('/overview', { signal }),
    refetchInterval: 10_000, refetchIntervalInBackground: false,
  })
  return <>
    <h1>Overview</h1><a href="/settings">Integration setup</a><a className="create" href="/apps?create=1">Create container</a><button onClick={()=>void query.refetch()} disabled={query.isFetching}>Refresh</button>
    {query.isPending && <p role="status">Loading overview…</p>}
    {query.isError && <LoadError error={query.error} retry={() => void query.refetch()} />}
    {query.data && (() => {
      const summary = query.data
      const { host, containers } = summary
      return <>
        <div className="card-grid">
          <section className="panel"><h2>Host</h2><p>{host.source || (summary.mode==='demo'?'Demo • host isolated':'Enable the Linux snapshot collector')}</p>
{Object.entries(host.errors??{}).map(([key,value])=><small key={key}>{key} · {value} </small>)}
{host.errors?.collector && <p>Check the collector service and read-only directory mount.</p>}<dl>
            <dt>CPU</dt><dd>{host.cpuPercent == null ? 'Unavailable' : host.cpuPercent.toFixed(1) + '%'}</dd>
            <dt>Load (1 min)</dt><dd>{host.load??"Unavailable"}</dd><dt>Swap</dt><dd>{capacity(host.swap)}</dd><dt>RAM used</dt><dd>{capacity(host.ram)}</dd>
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
        <Trends data={summary}/><section className="panel activity"><h2>Recent activity</h2>{summary.activity.length === 0 ? <p>No activity yet.</p> : <ul>
          {summary.activity.map(item => <li key={item.id}><time dateTime={item.createdAt}>{new Date(item.createdAt).toLocaleString()}</time> · {item.action} · {item.target} · {item.outcome}</li>)}
        </ul>}</section>
      </>
    })()}
  </>
}

export function EnvironmentIndicator() {
  const query = useQuery({
    queryKey: ['overview'], queryFn: ({ signal }) => api<OverviewData>('/overview', { signal }),
    refetchInterval: location.pathname === '/' ? false : 10_000, refetchIntervalInBackground: false,
  })
  const info = query.data
  if (!info) return query.isError ? <LoadError error={query.error} retry={() => void query.refetch()} /> : null
  if (info.mode === 'demo') return <aside className="environment demo" aria-label="Environment">Demo Mode — Docker resources are simulated. Changes do not affect your actual Docker Engine.</aside>
  return <aside className="environment" aria-label="Environment">
    <strong>Local Docker · {info.daemon === 'available' ? 'Connected' : 'Unavailable'}</strong>
    {info.engine && <span>Engine {info.engine.version} · {info.engine.os}/{info.engine.architecture}</span>}
    {info.containers && <span>{info.containers.running + info.containers.stopped} containers</span>}
    <span>Host metrics {info.host.source || 'unavailable'}</span>
    {info.lastConnection && <span>Last connected {new Date(info.lastConnection).toLocaleTimeString()}</span>}
    {info.daemon !== 'available' && <><span>Check that Docker is running and InfraLite can access the configured local socket.</span>
      <button disabled={query.isFetching} onClick={() => void query.refetch()}>Retry connection</button><a href="/settings">Integration settings</a></>}
  </aside>
}
