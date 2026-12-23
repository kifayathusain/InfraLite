export type Collection<T> = { items: T[]; nextCursor: string }
export type Item = { id: string; name: string; driver?: string; tags?: string[]; digests?: string[]; sizeBytes?: number }
export type Container = Item & {
  status?:string;ports?:string[];usage?:{cpuPercent:number|null;memoryBytes:number}; image: string; imageId: string; state: string; health: string; ownership: string
  composeProject?: string; composeService?: string; projectId?: string; appId?: string; startedAt?: string
  capabilities?: Record<string, string>
  networkIds: string[]; revision: string; canManage?: boolean; canRelease?: boolean
  mounts: { type: string; name?: string; destination: string; writable: boolean }[]
  restartPolicy?: string; restartRetries?: number; memoryBytes?: number; nanoCpus?: number; logDriver?: string
}

export const inventoryPages = [
  ['containers', 'Containers'], ['images', 'Images'], ['networks', 'Networks'], ['volumes', 'Volumes'],
] as const
export type Resource = typeof inventoryPages[number][0]
