export class ApiError extends Error {
  constructor(readonly status: number, readonly code: string, message: string) {
    super(message)
  }
}

export async function api<T>(path: string, options: RequestInit = {}): Promise<T> {
  const headers = new Headers(options.headers)
  if (options.body && !headers.has('Content-Type')) headers.set('Content-Type', 'application/json')
  const response = await fetch('/api/v1' + path, { ...options, headers, cache: 'no-store' })
  if (!response.ok) {
    const problem = await response.json().catch(() => ({}))
    if (response.status === 401 && path !== '/session') window.dispatchEvent(new Event('infralite-session-ended'))
    throw new ApiError(response.status, problem.code ?? 'request_failed', problem.message ?? 'The server could not complete the request.')
  }
  return response.status === 204 ? undefined as T : await response.json() as T
}

export function errorMessage(error: unknown) {
  return error instanceof Error ? error.message : 'The request failed.'
}

export type Session = { setupRequired: boolean; authenticated: boolean; csrfToken?: string }

