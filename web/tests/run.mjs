import { spawnSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'

const result = spawnSync('go', ['test', '-count=1', '-v', '-run', '^TestBrowserDemo$', './cmd/server'], {
  cwd: fileURLToPath(new URL('../../', import.meta.url)),
  env: { ...process.env, INFRALITE_TEST_BROWSER: '1' },
  stdio: 'inherit',
})
if (result.error) console.error(result.error.message)
process.exit(result.status ?? 1)
