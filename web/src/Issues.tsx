import {useQuery,useMutation} from '@tanstack/react-query'
import {api,errorMessage} from './api'
import {LoadError} from './display'

type Issue={id:number;condition:string;target:string;first:number;last:number;resolved:number|null;acknowledged:boolean;evidence:string}
function remedy(i:Issue){
 switch(i.condition){
 case 'Container health':return ['/containers/'+i.target,'Inspect health and logs']
 case 'Job':return ['/jobs#'+i.target,'Review job outcome']
 case 'Certificate':case 'Caddy probe':return ['/proxy','Check TLS and route revisions']
 case 'Collector':return ['/settings','Check collector and mount']
 case 'Disk':return ['/housekeeping','Review storage usage']
 default:return ['/','Review high-usage workloads']
 }
}
export function Issues({csrf}:{csrf:string}){
 const q=useQuery({queryKey:['issues'],queryFn:({signal})=>api<{items:Issue[]}>('/issues',{signal}),refetchInterval:15000,refetchIntervalInBackground:false})
 const ack=useMutation({mutationFn:(i:Issue)=>api('/issues/'+i.id+'/acknowledge',{method:'POST',headers:{'X-CSRF-Token':csrf},body:JSON.stringify({first:i.first})}),onSuccess:()=>q.refetch()})
 return <><h1>Health issues</h1>
 {q.isError&&<LoadError error={q.error} retry={()=>void q.refetch()}/>}
 {ack.isError&&<p role="alert">{errorMessage(ack.error)}</p>}
 {q.isPending&&<p>Checking observations…</p>}
 {q.data?.items.length===0&&<p>No recorded issues.</p>}
 {q.data?.items.map(i=>{
  const [url,action]=remedy(i)
  return <section className="panel activity" key={i.id}>
    <small>{i.resolved?'Resolved':i.acknowledged?'Acknowledged':['Container health','Caddy probe','Job'].includes(i.condition)?'Critical':'Warning'}</small>
    <h2>{i.condition} · {i.target}</h2><p>{i.evidence}</p>
    <p>First {new Date(i.first*1000).toLocaleString()} · Last {new Date(i.last*1000).toLocaleString()}</p>
    <div className="controls"><a href={url}>{action}</a>{!i.resolved&&!i.acknowledged&&<button disabled={ack.isPending} onClick={()=>ack.mutate(i)}>Acknowledge</button>}</div>
  </section>
 })}</>
}
