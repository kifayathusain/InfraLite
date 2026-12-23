import {useQuery} from '@tanstack/react-query'
import {api} from './api'
import {LoadError} from './display'

type Status={daemon?:string;host?:{source?:string;errors?:Record<string,string>};available?:boolean;readOnly?:boolean;applyConfigured?:boolean;rootConfigured?:boolean;composeAvailable?:boolean;items?:unknown[]}
const cards=[
 ['Docker','overview','containers','Check the local socket and its group ID.'],
 ['Host metrics','overview','', 'Run the collector and mount /run/infralite-host read-only.'],
 ['Caddy','proxy/routes','proxy','Select the target and shared directory, then verify the probe.'],
 ['Compose','projects','projects','Mount the approved root and use the Compose image.'],
 ['Registries','registries','registries','Use a master key file for saved credentials.'],
 ['PostgreSQL','instances','instances','Register an existing instance or provision one.'],
 ['Backup storage','destinations','backups','Check the backup directory and configure optional remote storage.'],
] as const
function Integration({card}:{card:typeof cards[number]}){
 const [title,path,link,help]=card
 const q=useQuery({queryKey:['integration',path],queryFn:({signal})=>api<Status>('/'+path,{signal}),retry:false})
 const d=q.data
 function result(v:Status){
  switch(title){
   case 'Docker':return v.daemon
   case 'Host metrics':return v.host?.errors?.collector||v.host?.source||'No host source'
   case 'Caddy':return !v.available?'Unavailable':v.readOnly?'Inspection only':v.applyConfigured?'Apply configured':'Preview only'
   case 'Compose':return !v.rootConfigured?'Root unavailable':v.composeAvailable?'Plugin available':'Plugin unavailable'
   default:return (v.items?.length??0)+' records on first page'
  }
 }
 return <section className="panel"><h2>{title}</h2>
 {q.isPending&&<p>Checking…</p>}
 {q.isError&&<LoadError error={q.error} retry={()=>void q.refetch()}/>}
 {d&&<><strong>{result(d)}</strong><p>Checked {new Date(q.dataUpdatedAt).toLocaleTimeString()}</p></>}
 <p>{help}</p><div className="controls"><a href={'/'+link}>Open {title}</a><button disabled={q.isFetching} onClick={()=>void q.refetch()}>Recheck</button></div></section>
}
export function SettingsPage(){
 return <><h1>Integrations</h1><p>Docker, host metrics, Caddy and Compose use operator settings. Recreate the manager after environment or mount changes. Edit saved connections and destinations on their respective pages. Counts reflect saved records only. Use connection tests there to verify access.</p>
 <div className="card-grid">{cards.map(card=><Integration key={card[0]} card={card}/>)}</div></>
}
