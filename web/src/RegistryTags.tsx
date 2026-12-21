import { type FormEvent, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { LoadError } from './display'
import { api } from './api'
import type { Collection } from './resources'

export function RegistryTags({ id }: { id: string }) {
  const [repository, setRepository] = useState('')
  const [cursor, setCursor] = useState('')
  const tags = useQuery({
    queryKey: ['registry-tags', id, repository, cursor],
    queryFn: ({ signal }) => api<Collection<string>>('/registries/' + id + '/tags?' + new URLSearchParams({ repository, cursor }), { signal }),
    enabled: !!repository,
  })
  function search(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setCursor('')
    setRepository(String(new FormData(event.currentTarget).get('repository')).trim())
  }
  return <details>
    <summary>Browse tags</summary>
    <form className="settings-form" onSubmit={search}>
      <label>Repository path<input name="repository" placeholder="example/site" required /></label>
      <button>List tags</button>
    </form>
    {repository && tags.isPending && <p role="status">Loading tags…</p>}
    {tags.isError && <LoadError error={tags.error} retry={() => void tags.refetch()} />}
    {tags.data?.items.length === 0 && <p>No tags found.</p>}
    <ul>{tags.data?.items.map(tag => <li key={tag}><code>{tag}</code></li>)}</ul>
    {tags.data?.nextCursor && <button onClick={() => setCursor(tags.data.nextCursor)}>Next tags</button>}
    {cursor && <button onClick={() => setCursor('')}>First page</button>}
  </details>
}
