import { ApiError, graphQLRequest } from './api.ts'

export type TailscaleUpdateState = 'IDLE' | 'UPDATING' | 'SUCCEEDED' | 'FAILED'

export interface TailscaleClientUpdate {
  currentVersion: string
  latestVersion: string | null
  updateAvailable: boolean
  urgentSecurityUpdate: boolean
  checkedAt: string | null
  autoUpdate: boolean
  state: TailscaleUpdateState
  targetVersion: string | null
  startedAt: string | null
  finishedAt: string | null
}

const FIELDS = 'currentVersion latestVersion updateAvailable urgentSecurityUpdate checkedAt autoUpdate state targetVersion startedAt finishedAt'

// Tailscale client versions are plain MAJOR.MINOR.PATCH, as the backend requires.
export function tailscaleVersionValid(value: unknown): value is string {
  return typeof value === 'string' && /^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$/.test(value)
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function optionalDate(value: unknown): boolean {
  return value === null || (typeof value === 'string' && Number.isFinite(Date.parse(value)))
}

function optionalVersion(value: unknown): boolean {
  return value === null || tailscaleVersionValid(value)
}

function validUpdate(value: unknown): value is TailscaleClientUpdate {
  return isRecord(value) && tailscaleVersionValid(value.currentVersion) && optionalVersion(value.latestVersion) &&
    typeof value.updateAvailable === 'boolean' && typeof value.urgentSecurityUpdate === 'boolean' &&
    typeof value.autoUpdate === 'boolean' && optionalDate(value.checkedAt) &&
    typeof value.state === 'string' && ['IDLE', 'UPDATING', 'SUCCEEDED', 'FAILED'].includes(value.state) &&
    optionalVersion(value.targetVersion) && optionalDate(value.startedAt) && optionalDate(value.finishedAt) &&
    (!value.updateAvailable || value.latestVersion !== null)
}

const operations = {
  TailscaleClientUpdate: {
    field: 'tailscaleClientUpdate', timeout: 30_000,
    query: `query TailscaleClientUpdate { tailscaleClientUpdate { ${FIELDS} } }`,
  },
  CheckTailscaleUpdate: {
    // The server allows 30 seconds to reach Tailscale's package server.
    field: 'checkTailscaleUpdate', timeout: 45_000,
    query: `mutation CheckTailscaleUpdate { checkTailscaleUpdate { ${FIELDS} } }`,
  },
  UpdateTailscale: {
    field: 'updateTailscale', timeout: 30_000,
    query: `mutation UpdateTailscale($version: String!) { updateTailscale(version: $version) { ${FIELDS} } }`,
  },
}

async function updateRequest(token: string, operation: keyof typeof operations,
  variables: object = {}, signal?: AbortSignal): Promise<TailscaleClientUpdate> {
  const { field, query, timeout: delay } = operations[operation]
  const timeout = new AbortController()
  const timer = setTimeout(() => timeout.abort(), delay)
  try {
    const data = await graphQLRequest(token, operation, query, variables,
      signal ? AbortSignal.any([signal, timeout.signal]) : timeout.signal, 'Tailscale update', {
        failure: 'Unable to complete the Tailscale update request. Please try again.',
        invalid: 'The server returned an invalid Tailscale version.',
      })
    const update: unknown = data[field]
    if (!validUpdate(update)) throw new ApiError('The server returned an invalid Tailscale version.', 200)
    return update
  } catch (error) {
    if (timeout.signal.aborted && !signal?.aborted) throw new Error('The Tailscale update request timed out. Reload the Tailscale version before trying again.')
    throw error
  } finally {
    clearTimeout(timer)
  }
}

export function tailscaleClientUpdateRequest(token: string, signal?: AbortSignal): Promise<TailscaleClientUpdate> {
  return updateRequest(token, 'TailscaleClientUpdate', {}, signal)
}

export function checkTailscaleUpdateRequest(token: string, signal?: AbortSignal): Promise<TailscaleClientUpdate> {
  return updateRequest(token, 'CheckTailscaleUpdate', {}, signal)
}

// Starting an update is never retried: reload the version to learn whether an
// interrupted request started one.
export async function updateTailscaleRequest(token: string, version: string, signal?: AbortSignal): Promise<TailscaleClientUpdate> {
  if (!tailscaleVersionValid(version)) throw new Error('Check for updates and choose the version shown.')
  const update = await updateRequest(token, 'UpdateTailscale', { version }, signal)
  if (update.targetVersion !== version || update.state === 'IDLE') throw new Error('The server did not confirm that the Tailscale update started.')
  return update
}

