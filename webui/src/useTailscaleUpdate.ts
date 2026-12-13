import { useCallback, useEffect, useRef, useState } from 'react'
import { isSessionError } from './api'
import {
  checkTailscaleUpdateRequest, tailscaleClientUpdateRequest, updateTailscaleRequest,
  type TailscaleClientUpdate,
} from './tailscaleUpdate'

const POLL_MS = 3_000
// apt usually finishes in under a minute; stop polling well after that.
const WATCH_MS = 10 * 60_000

export type TailscaleUpdateAction = 'loading' | 'checking' | 'updating'

// useTailscaleUpdate loads the Tailscale client version and, while an update
// runs, polls until it finishes. tailscaled restarts during an update, so a
// failed poll is reported as a lost connection rather than an error.
export function useTailscaleUpdate(accessToken: string | null, logout: () => void) {
  const [update, setUpdate] = useState<TailscaleClientUpdate | null>(null)
  const [busy, setBusy] = useState<TailscaleUpdateAction | null>('loading')
  const [error, setError] = useState('')
  const [connectionLost, setConnectionLost] = useState(false)
  // When watching began, or null when not watching an update.
  const [watchStarted, setWatchStarted] = useState<number | null>(null)
  const [watchExpired, setWatchExpired] = useState(false)
  const [polls, setPolls] = useState(0)
  const request = useRef<AbortController | null>(null)

  const receive = useCallback((next: TailscaleClientUpdate) => {
    setUpdate(next)
    setError('')
    setConnectionLost(false)
    setWatchStarted(started => next.state === 'UPDATING' ? started ?? Date.now() : null)
    if (next.state !== 'UPDATING') setWatchExpired(false)
  }, [])

  const run = useCallback(async (action: TailscaleUpdateAction, version = '') => {
    if (!accessToken) return
    request.current?.abort()
    const controller = new AbortController()
    request.current = controller
    setBusy(action)
    try {
      const next = action === 'checking' ? await checkTailscaleUpdateRequest(accessToken, controller.signal) :
        action === 'updating' ? await updateTailscaleRequest(accessToken, version, controller.signal) :
          await tailscaleClientUpdateRequest(accessToken, controller.signal)
      if (!controller.signal.aborted) receive(next)
    } catch (reason) {
      if (controller.signal.aborted) return
      if (isSessionError(reason)) logout()
      setError(reason instanceof Error ? reason.message : 'Unable to complete the Tailscale update request. Please try again.')
      // An interrupted start may still have begun the update; poll to find out.
      if (action === 'updating') setWatchStarted(started => started ?? Date.now())
    } finally {
      if (!controller.signal.aborted) setBusy(null)
    }
  }, [accessToken, logout, receive])

  useEffect(() => {
    void run('loading')
    return () => { request.current?.abort() }
  }, [run])

  useEffect(() => {
    if (watchStarted === null || !accessToken || busy) return
    const controller = new AbortController()
    const timer = window.setTimeout(async () => {
      if (Date.now() - watchStarted >= WATCH_MS) { setWatchStarted(null); setWatchExpired(true); return }
      request.current = controller
      try {
        const next = await tailscaleClientUpdateRequest(accessToken, controller.signal)
        if (!controller.signal.aborted) receive(next)
      } catch (reason) {
        if (controller.signal.aborted) return
        if (isSessionError(reason)) { logout(); return }
        setConnectionLost(true)
      }
      if (!controller.signal.aborted) setPolls(count => count + 1)
    }, POLL_MS)
    return () => { window.clearTimeout(timer); controller.abort() }
  }, [watchStarted, polls, accessToken, busy, logout, receive])

  return {
    update, busy, error, connectionLost, watchExpired,
    watching: watchStarted !== null,
    reload: () => run('loading'),
    check: () => run('checking'),
    start: (version: string) => run('updating', version),
  }
}
