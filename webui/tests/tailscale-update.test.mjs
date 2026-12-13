import assert from 'node:assert/strict'
import test from 'node:test'
import { isSessionError } from '../src/api.ts'
import {
  checkTailscaleUpdateRequest, tailscaleClientUpdateRequest, tailscaleVersionValid, updateTailscaleRequest,
} from '../src/tailscaleUpdate.ts'

const idle = {
  currentVersion: '1.102.4', latestVersion: null, updateAvailable: false, urgentSecurityUpdate: false,
  checkedAt: null, autoUpdate: true, state: 'IDLE', targetVersion: null, startedAt: null, finishedAt: null,
}
const checked = { ...idle, latestVersion: '1.106.5', updateAvailable: true, checkedAt: '2026-12-12T18:00:00Z' }
const updating = { ...checked, state: 'UPDATING', targetVersion: '1.106.5', startedAt: '2026-12-12T18:01:00Z' }

test('the Tailscale version is read, checked and updated through GraphQL', async (t) => {
  const fetch = t.mock.method(globalThis, 'fetch', async () => Response.json({ data: { tailscaleClientUpdate: idle } }))
  assert.deepEqual(await tailscaleClientUpdateRequest('token'), idle)
  let [url, options] = fetch.mock.calls[0].arguments
  assert.equal(url, '/api/v1/query')
  assert.equal(options.headers.Authorization, 'Bearer token')
  let body = JSON.parse(options.body)
  assert.equal(body.operationName, 'TailscaleClientUpdate')
  assert.match(body.query, /query TailscaleClientUpdate \{ tailscaleClientUpdate \{ currentVersion latestVersion updateAvailable/)

  fetch.mock.mockImplementation(async () => Response.json({ data: { checkTailscaleUpdate: checked } }))
  assert.deepEqual(await checkTailscaleUpdateRequest('token'), checked)
  body = JSON.parse(fetch.mock.calls[1].arguments[1].body)
  assert.equal(body.operationName, 'CheckTailscaleUpdate')
  assert.match(body.query, /^mutation CheckTailscaleUpdate/)

  fetch.mock.mockImplementation(async () => Response.json({ data: { updateTailscale: updating } }))
  assert.deepEqual(await updateTailscaleRequest('token', '1.106.5'), updating)
  ;[url, options] = fetch.mock.calls[2].arguments
  body = JSON.parse(options.body)
  assert.equal(body.operationName, 'UpdateTailscale')
  assert.deepEqual(body.variables, { version: '1.106.5' })
  assert.match(body.query, /updateTailscale\(version: \$version\)/)
})

test('an update must name a plain version and be confirmed by the server', async (t) => {
  const fetch = t.mock.method(globalThis, 'fetch', async () => Response.json({ data: { updateTailscale: updating } }))
  for (const version of ['', 'v1.106.5', '1.106', '1.106.5 --track=unstable', '--help']) {
    await assert.rejects(updateTailscaleRequest('token', version), /Check for updates and choose the version shown/)
  }
  assert.equal(fetch.mock.callCount(), 0)
  for (const update of [{ ...updating, targetVersion: '1.104.0' }, { ...checked }, { ...updating, state: 'IDLE' }]) {
    fetch.mock.mockImplementation(async () => Response.json({ data: { updateTailscale: update } }))
    await assert.rejects(updateTailscaleRequest('token', '1.106.5'), /did not confirm that the Tailscale update started/)
  }
})

test('invalid Tailscale update data is rejected', async (t) => {
  const fetch = t.mock.method(globalThis, 'fetch')
  for (const update of [
    null, { ...idle, currentVersion: '' }, { ...idle, currentVersion: '1.102.4-t3caf7d9e7' }, { ...idle, state: 'RUNNING' },
    { ...idle, latestVersion: 'latest' }, { ...idle, checkedAt: 'yesterday' }, { ...idle, updateAvailable: true },
    { ...idle, autoUpdate: 'true' }, { ...idle, finishedAt: 42 },
  ]) {
    fetch.mock.mockImplementation(async () => Response.json({ data: { tailscaleClientUpdate: update } }))
    await assert.rejects(tailscaleClientUpdateRequest('token'), /invalid Tailscale version/, JSON.stringify(update))
  }
})

test('Tailscale update errors keep server messages and session failures', async (t) => {
  const fetch = t.mock.method(globalThis, 'fetch', async () => Response.json({ data: null, errors: [{ message: 'A Tailscale update is already running. Wait for it to finish' }] }))
  await assert.rejects(updateTailscaleRequest('token', '1.106.5'), { message: 'A Tailscale update is already running. Wait for it to finish', isGraphQLError: true })
  fetch.mock.mockImplementation(async () => Response.json({ message: 'invalid jwt' }, { status: 401 }))
  await assert.rejects(tailscaleClientUpdateRequest('token'), error => isSessionError(error))
  fetch.mock.mockImplementation(async () => new Response('bad gateway', { status: 502 }))
  await assert.rejects(checkTailscaleUpdateRequest('token'), /Unable to complete the Tailscale update request/)
})

test('a Tailscale update check times out and releases its timer', async (t) => {
  let triggerTimeout, cleared = 0
  t.mock.method(globalThis, 'setTimeout', (callback, delay) => { assert.equal(delay, 45_000); triggerTimeout = callback; return 23 })
  t.mock.method(globalThis, 'clearTimeout', id => { assert.equal(id, 23); cleared++ })
  t.mock.method(globalThis, 'fetch', async (_url, options) => new Promise((_resolve, reject) => {
    options.signal.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))
  }))
  const request = checkTailscaleUpdateRequest('token')
  triggerTimeout()
  await assert.rejects(request, /request timed out/)
  assert.equal(cleared, 1)
})

test('only plain Tailscale versions are valid', () => {
  for (const version of ['1.102.4', '1.106.5', '0.0.1']) assert.ok(tailscaleVersionValid(version), version)
  for (const version of ['', 'v1.102.4', '1.102', '1.102.4-t3caf7d9e7', '1.102.4.1', null, 1.1]) assert.ok(!tailscaleVersionValid(version), String(version))
})
