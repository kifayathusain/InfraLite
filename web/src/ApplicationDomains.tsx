export type Domains = { domain: string; aliases?: string[]; tls?: string }

export function domainSettings(data: FormData): Domains | undefined {
  const domain = String(data.get('domain') ?? '').trim()
  if (!domain) return undefined
  const aliases = String(data.get('domainAliases') ?? '').split(/[ ,]+/).filter(Boolean)
  return { domain, aliases, tls: String(data.get('domainTLS') ?? 'auto') }
}

export function ApplicationDomains({ domains }: { domains?: Domains }) {
  return <fieldset>
    <legend>Optional Caddy publication</legend>
    <label>Primary domain<input name="domain" defaultValue={domains?.domain} placeholder="app.example.com" /></label>
    <label>Domain aliases<input name="domainAliases" defaultValue={domains?.aliases?.join(', ')} /></label>
    <label>Domain HTTPS<select name="domainTLS" defaultValue={domains?.tls ?? 'auto'}>
      <option value="auto">Automatic HTTPS</option>
      <option value="internal">Internal test CA</option>
      <option value="http">HTTP only</option>
    </select></label>
  </fieldset>
}
