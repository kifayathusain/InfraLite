import { expect, test } from '@playwright/test'

test('backup console actions with deterministic API fixture', async ({ page }) => {
  test.skip(!process.env.INFRALITE_BACKUP_UI_FIXTURE, 'requires the opt-in Vite recovery UI fixture')
  const id = 'a'.repeat(64)
  const backup = 'b'.repeat(64)
  let created = false
  let globals = false
  const seen: string[] = []
  await page.route('**/api/v1/**', async route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    const json = (data: unknown, status = 200) => route.fulfill({ json: data, status })
    if (path === '/api/v1/session') return json({ authenticated: true, setupRequired: false, csrfToken: 'fixture' })
    if (request.method() === 'POST') {
      expect(request.headers()['x-csrf-token']).toBe('fixture')
      seen.push(path)
      if (path === '/api/v1/backups') {
        if (request.postDataJSON().globals) {
          expect(request.postDataJSON()).toEqual({ instanceId: id, database: '', globals: true })
          globals = true
          return json({ jobId: 'globals-job', state: 'queued' }, 202)
        }
        expect(request.postDataJSON()).toEqual({ instanceId: id, database: 'app', encrypt: true })
        created = true
        return json({ jobId: 'backup-job', state: 'queued' }, 202)
      }
      if (path === '/api/v1/restores') expect(request.postDataJSON()).toEqual({ instanceId: id, backupId: backup, database: 'fresh', confirmName: 'fresh' })
      return json({ jobId: path.includes('restores') ? 'restore-job' : 'verify-job', state: 'queued' }, 202)
    }
    if (path === '/api/v1/instances') return json({ items: [{ id, name: 'fixture' }], nextCursor: '' })
    if (path.endsWith('/databases')) return json({ items: [{ name: 'app' }] })
    if (path.startsWith('/api/v1/jobs/')) return json({ state: 'succeeded', message: 'Fixture job completed' })
    if (path === '/api/v1/backups' && created) {
      const metadata = { instanceId: id, bytes: 1024, checksum: 'fixture-hash', sourceVersion: '18', createdAt: '2026-12-21T00:00:00Z' }
      return json({ items: [
        { ...metadata, id: backup, database: 'app', format: 'pg-custom-aesgcm-v1', verification: 'archive_checked' },
        ...(globals ? [{ ...metadata, id: 'c'.repeat(64), database: '[cluster globals]', format: 'pg-globals-sql-aesgcm-v1', verification: 'globals_exported' }] : []),
      ], nextCursor: '' })
    }
    return json({ items: [], nextCursor: '' })
  })
  await page.goto('/backups')
  await expect(page.getByRole('heading', { name: 'Backup & recovery' })).toBeVisible()
  await page.getByRole('combobox', { name: 'PostgreSQL instance', exact: true }).selectOption(id)
  await page.getByRole('combobox', { name: 'Database', exact: true }).selectOption('app')
  const manual = page.getByRole('heading', { name: 'Manual database backup' }).locator('..')
  await manual.getByRole('checkbox', { name: 'Encrypt archive (up to 32 MiB)' }).check()
  await manual.getByRole('button', { name: 'Create backup', exact: true }).click()
  await expect(page.getByText('archive checked', { exact: false })).toBeVisible()
  await expect(page.getByRole('link', { name: 'Download archive' })).toHaveAttribute('href', '/api/v1/backups/' + backup + '/download')
  await page.getByRole('button', { name: 'Verify archive' }).click()
  await expect.poll(() => seen).toContain('/api/v1/backups/' + backup + '/verify')
  await page.getByRole('button', { name: 'Export globals for selected instance' }).click()
  await expect(page.getByText('globals exported', { exact: false })).toBeVisible()
  const restore = page.getByRole('heading', { name: 'Restore into a new database' }).locator('..')
  await restore.getByRole('combobox', { name: 'Backup', exact: true }).selectOption(backup)
  await restore.getByRole('combobox', { name: 'Target instance' }).selectOption(id)
  await restore.getByLabel('New database name', { exact: true }).fill('fresh')
  await restore.getByLabel('Confirm new database name').fill('fresh')
  await restore.getByRole('button', { name: 'Restore database' }).click()
  await expect.poll(() => seen).toContain('/api/v1/restores')
})

test('daily schedule shows independent retention and a cloud-only archive', async ({ page }) => {
  test.skip(!process.env.INFRALITE_BACKUP_UI_FIXTURE, 'requires the opt-in Vite recovery UI fixture')
  const instanceId = 'a'.repeat(64)
  const destinationId = 'd'.repeat(64)
  const archive = 'b'.repeat(64)
  const schedule = { instanceId, destinationId, database: 'app', zone: 'Asia/Kolkata', hour: 2, minute: 0, localDays: 7, cloudDays: 30, enabled: true, encrypt: false }
  let saved = false
  await page.route('**/api/v1/**', async route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    const json = (data: unknown, status = 200) => route.fulfill({ json: data, status })
    if (path === '/api/v1/session') return json({ authenticated: true, setupRequired: false, csrfToken: 'fixture' })
    if (path === '/api/v1/instances') return json({ items: [{ id: instanceId, name: 'fixture' }] })
    if (path === '/api/v1/destinations') return json({ items: [{ id: destinationId, bucket: 'fixture-bucket', prefix: 'scheduled' }] })
    if (path === '/api/v1/schedules' && request.method() === 'POST') {
      expect(request.headers()['x-csrf-token']).toBe('fixture')
      expect(request.postDataJSON()).toEqual(schedule)
      saved = true
      return json(schedule, 201)
    }
    if (path === '/api/v1/schedules' && saved) return json({ items: [{ ...schedule, id: 'daily', nextRun: '2026-12-22T20:30:00Z' }] })
    if (path === '/api/v1/backups') return json({ items: [{ id: archive, database: 'app', bytes: 1024, checksum: 'fixture-hash', format: 'pg-custom', verification: 'archive_checked', sourceVersion: '18', createdAt: '2026-12-21T00:00:00Z', localExpired: true, remoteGeneration: '42' }] })
    return json({ items: [], nextCursor: '' })
  })
  await page.goto('/backups')
  const schedules = page.getByRole('heading', { name: 'Daily schedules' }).locator('..')
  await schedules.getByRole('combobox', { name: 'Instance', exact: true }).selectOption(instanceId)
  await schedules.getByRole('textbox', { name: 'Database name' }).fill('app')
  await schedules.getByRole('combobox', { name: 'Cloud destination' }).selectOption(destinationId)
  await schedules.getByRole('button', { name: 'Save schedule' }).click()
  await expect(schedules.getByRole('listitem')).toContainText(/Asia\/Kolkata.*Next:.*7 local days.*30 cloud days/)
  await expect(page.getByText('Local copy expired. Restore from the recorded cloud copy.')).toBeVisible()
  await expect(page.getByRole('link', { name: 'Download archive' })).toHaveCount(0)
  const restore = page.getByRole('heading', { name: 'Restore into a new database' }).locator('..')
  await expect(restore.getByRole('option', { name: /cloud only/ })).toHaveAttribute('value', archive)
})

test('cloud upload retries at its saved destination and confirms the returned generation', async ({ page }) => {
  test.skip(!process.env.INFRALITE_BACKUP_UI_FIXTURE, 'requires the opt-in Vite recovery UI fixture')
  const id = 'b'.repeat(64)
  const destinationId = 'd'.repeat(64)
  let uploaded = false
  let removed = false
  await page.route('**/api/v1/**', async route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    const json = (data: unknown, status = 200) => route.fulfill({ json: data, status })
    if (path === '/api/v1/session') return json({ authenticated: true, setupRequired: false, csrfToken: 'fixture' })
    if (path === '/api/v1/destinations') return json({ items: [
      { id: destinationId, bucket: 'fixture-bucket', prefix: 'backups' },
      { id: 'e'.repeat(64), bucket: 'other-fixture-bucket', prefix: 'unrelated' },
    ] })
    if (path === '/api/v1/backups') return json({ items: [{
      id, database: 'app', bytes: 1024, checksum: 'fixture-hash', verification: 'archive_checked',
      sourceVersion: '18', createdAt: '2026-12-21T00:00:00Z',
      ...(uploaded ? { remoteDestination: destinationId, remoteGeneration: '42' } : { pendingDestination: destinationId }),
    }] })
    if (request.method() === 'POST') {
      expect(request.headers()['x-csrf-token']).toBe('fixture')
      if (path === '/api/v1/destinations/' + destinationId + '/test') return json({ connected: true })
      if (path === '/api/v1/backups/' + id + '/upload') {
        expect(request.postDataJSON()).toEqual({ destinationId })
        uploaded = true
        return json({ jobId: 'upload-job', state: 'queued' }, 202)
      }
      if (path === '/api/v1/backups/' + id + '/cloud-delete') {
        expect(request.postDataJSON()).toEqual({ confirmId: id, generation: '42' })
        removed = true
        return json({ jobId: 'delete-job', state: 'queued' }, 202)
      }
    }
    if (path.startsWith('/api/v1/jobs/')) return json({ state: 'succeeded' })
    return json({ items: [], nextCursor: '' })
  })
  await page.goto('/backups')
  await expect(page.getByText('Cloud upload pending. Retry from Google Cloud Storage.')).toBeVisible()
  const cloud = page.getByRole('heading', { name: 'Google Cloud Storage' }).locator('..')
  await cloud.getByRole('listitem').filter({ hasText: 'fixture-bucket/backups' }).getByRole('button', { name: 'Test connection' }).click()
  await expect(page.getByText('Saved or connection checked.')).toBeVisible()
  await cloud.getByRole('combobox', { name: 'Archive to upload' }).selectOption(id)
  await expect(cloud.getByRole('combobox', { name: 'Destination', exact: true })).toHaveValue(destinationId)
  await expect(cloud.getByRole('combobox', { name: 'Destination', exact: true })).toBeDisabled()
  await cloud.getByRole('button', { name: 'Retry upload' }).click()
  await expect(page.getByText('Cloud generation: 42')).toBeVisible()
  await page.getByRole('textbox', { name: /Type backup ID/ }).fill(id)
  await page.getByRole('button', { name: 'Delete remote copy' }).click()
  await expect.poll(() => removed).toBe(true)
})
