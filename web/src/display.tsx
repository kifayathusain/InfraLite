import { errorMessage } from './api'

export function LoadError({ error, retry }: { error: unknown; retry: () => void }) {
  return <div role="alert"><p>{errorMessage(error)}</p><button onClick={retry}>Retry</button></div>
}

export function bytes(value: number) {
  const unit = value >= 2 ** 30 ? 'GiB' : value >= 2 ** 20 ? 'MiB' : value >= 1024 ? 'KiB' : 'B'
  const divisor = { GiB: 2 ** 30, MiB: 2 ** 20, KiB: 1024, B: 1 }[unit]
  return (value / divisor).toLocaleString(undefined, { maximumFractionDigits: 1 }) + ' ' + unit
}
