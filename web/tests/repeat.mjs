import { spawnSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'

const cwd = fileURLToPath(new URL('../../', import.meta.url))
let failed = false
for (const run of [1, 2]) {
  console.log('Isolated demo journey ' + run + '/2')
  const result = spawnSync('go', ['test', '-count=1', '-v', '-run', '^TestBrowserDemo$', './cmd/server'], {
    cwd, env: { ...process.env, INFRALITE_TEST_BROWSER: '1', INFRALITE_TEST_ONLY_DEMO: '1', INFRALITE_WEB_PG_HOST: '', INFRALITE_BACKUP_UI_FIXTURE: '' }, stdio: 'inherit',
  })
  if (result.error) console.error(result.error.message)
  if (result.status !== 0) failed = true
}
process.exit(failed ? 1 : 0)

