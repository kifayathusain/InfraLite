import { ProxyRevisions } from './ProxyRevisions'
import { RouteEditor } from './RouteEditor'
import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { api,errorMessage } from './api'
import { LoadError } from './display'

type CaddyView = {
  authority:string; liveReadable:boolean; probeConfigured:boolean; available: boolean; readOnly: boolean; applyConfigured: boolean; version?: string
  target?: { health:string; explicit:boolean; fileBind:boolean; name: string; config?: string; mountDestination?: string; networks: string[] }
  diagnostics: string[]; imports: string[]; sources: Record<string, string>
  certificates?:Record<string,{issuer:string;expiry:string;days:number;verified:boolean}>
  routes: { upstream?:string; addresses: string[]; source: string; extractable: boolean }[]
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
      <section className="panel"><h2>Connect existing Caddy</h2><Selection csrf={csrf} refresh={()=>void config.refetch()}/>
        <ol><li>Discover a running Caddy container. For multiple candidates, persist INFRALITE_CADDY_CONTAINER in the manager environment and recreate only InfraLite.</li>
        <li>Check configuration authority. Use one writer. A shared directory needs INFRALITE_CADDY_DIR and the matching INFRALITE_CADDY_HOST_DIR. Keep port 2019 private.</li>
        <li>Set a private probe origin before applying routes. Connection tests do not reload Caddy.</li></ol>
        <button disabled={config.isFetching} onClick={()=>void config.refetch()}>Test connection</button>
        <h2>Installation</h2>
        {config.data.target && <dl>
          <dt>Selection</dt><dd>{config.data.target.explicit?'Operator environment':'Inspection only'}</dd>
          <dt>Docker health</dt><dd>{config.data.target.health}</dd>
          <dt>Authority</dt><dd>{config.data.authority}</dd>
          <dt>Live configuration</dt><dd>{config.data.liveReadable?'Verified':'Unverified'}</dd>
          <dt>Probe</dt><dd>{config.data.probeConfigured?'Configured':'Missing'}</dd>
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
        {config.data.routes.length ? <ul>{config.data.routes.map((route, index) => <li key={index}>{route.addresses.join(', ')} · {route.source} → {route.upstream||'Custom directives'}</li>)}</ul> : <p>No Caddyfile sites available.</p>}
        <p>Adapted hosts {config.data.adaptedHosts.join(', ') || 'unavailable'}</p>
        <h3>Certificates</h3>
        {config.data.adaptedHosts.map(h=>{
          const cert=config.data.certificates?.[h]
          return <p key={h}>{h} · {cert?(cert.verified?'Verified':'Unverified')+' · '+cert.issuer+' · '+new Date(cert.expiry).toLocaleDateString()+' · '+cert.days+' days remaining':'Unknown — check HTTPS probe, trust roots and host name'}</p>
        })}
        {!config.data.adaptedHosts.length&&<p>Certificate status unknown · no observable hosts</p>}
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

function Selection({csrf,refresh}:{csrf:string;refresh:()=>void}){
 const q=useQuery({queryKey:['caddy-targets'],queryFn:({signal})=>api<{editable:boolean;selected:string;items:{id:string;name:string}[]}>('/proxy/targets',{signal})})
 const [id,choose]=useState<string>()
 const [status,report]=useState('')
 const [busy,lock]=useState(false)
 if(q.isError)return <LoadError error={q.error} retry={()=>void q.refetch()}/>
 if(!q.data?.editable)return null
 const selected=id??q.data.selected
 async function test(save:boolean){
 lock(true)
 try{
 const result=await api<{version:string}>('/proxy/targets',{method:'POST',headers:{'X-CSRF-Token':csrf},body:JSON.stringify({id:selected,expected:q.data?.selected,save})})
 report((save?'Saved inspection choice. ':'Verified binary. ')+result.version)
 if(save){await q.refetch();refresh()}
 }catch(e){report(errorMessage(e));await q.refetch()}finally{lock(false)}
 }
 return <div className="controls"><label>Inspection target<select disabled={busy} value={selected} onChange={e=>{choose(e.target.value);report('')}}>
 <option value="">Automatic discovery</option>
 {selected&&!q.data.items.some(i=>i.id===selected)&&<option value={selected}>Missing target</option>}
 {q.data.items.map(i=><option key={i.id} value={i.id}>{i.name}</option>)}</select></label>
 <button disabled={!selected||busy} onClick={()=>void test(false)}>Test target</button>
 <button disabled={busy} onClick={()=>void test(true)}>Save inspection choice</button><p role="status">{status}</p></div>
}
