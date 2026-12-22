/**
 * Realtime stream (GET /api/v1/sites/{id}/live, Server-Sent Events) read with fetch, because
 * EventSource cannot send the Authorization header. One connection per site, shared by every
 * subscriber (the ledger row and the Realtime page), reconnecting with backoff.
 */
import { useCallback, useEffect, useState, useSyncExternalStore } from 'react'
import { ApiError, apiError } from '@/lib/api/client'
import { t } from '@/lib/i18n'
import type { paths } from './api/schema.gen'
import { getToken } from './auth'

export type Realtime =
  paths['/api/v1/sites/{id}/realtime']['get']['responses']['200']['content']['application/json']
export type RealtimeAction = Realtime['feed'][number]

export interface LiveState {
  snapshot?: Realtime
  /** connecting: no snapshot yet · live · reconnecting: retrying after a drop · error: gave up. */
  status: 'connecting' | 'live' | 'reconnecting' | 'error'
  /** Date.now() of the last snapshot. */
  receivedAt?: number
  error?: string
}

/** A snapshot older than this is shown as stale (the server sends one every 5 s). */
export const STALE_MS = 15_000
/** No bytes for this long: the connection is presumed dead and reopened. */
const WATCHDOG_MS = 20_000
/** Keep a stream briefly after its last subscriber leaves (route changes remount the page). */
const LINGER_MS = 2_000

/** Splits complete SSE frames off `buffer`; comment lines and unknown fields are ignored. */
export function parseSSE(buffer: string): {
  events: { event: string; data: string }[]
  rest: string
} {
  const text = buffer.replace(/\r\n?/g, '\n')
  const frames = text.split('\n\n')
  const rest = frames.pop() ?? ''
  const events: { event: string; data: string }[] = []
  for (const frame of frames) {
    let event = 'message'
    const data: string[] = []
    for (const line of frame.split('\n')) {
      if (line.startsWith('event:')) event = line.slice(6).trim()
      else if (line.startsWith('data:')) data.push(line.slice(5).replace(/^ /, ''))
    }
    if (data.length) events.push({ event, data: data.join('\n') })
  }
  return { events, rest }
}

/** Reconnect delay: 1 s, 2 s, 4 s … capped at 30 s, with ±20 % jitter so clients spread out. */
export function backoff(attempt: number, random = Math.random): number {
  return Math.round(Math.min(30_000, 1000 * 2 ** attempt) * (0.8 + 0.4 * random()))
}

class Stream {
  state: LiveState = { status: 'connecting' }
  listeners = new Set<() => void>()
  private ctrl?: AbortController
  private stopped = false
  private wake?: () => void
  /** The reconnect loop is active; it ends for good on 401/403/404 until retryNow restarts it. */
  private running = false
  linger?: ReturnType<typeof setTimeout>

  constructor(readonly siteId: number) {
    void this.loop()
    window.addEventListener('online', this.retryNow)
  }

  set(patch: Partial<LiveState>) {
    this.state = { ...this.state, ...patch }
    for (const l of this.listeners) l()
  }

  /** Skips the backoff wait, or reconnects after an error (Retry button, network back online, reauth). */
  retryNow = () => {
    if (this.stopped) return
    if (this.running) this.wake?.()
    else {
      this.set({ status: this.state.snapshot ? 'reconnecting' : 'connecting', error: undefined })
      void this.loop()
    }
  }

  stop() {
    this.stopped = true
    window.removeEventListener('online', this.retryNow)
    this.ctrl?.abort()
    this.wake?.()
  }

  private async loop() {
    this.running = true
    try {
      await this.run()
    } finally {
      this.running = false
    }
  }

  private async run() {
    let attempt = 0
    while (!this.stopped) {
      const ctrl = new AbortController()
      this.ctrl = ctrl
      let watchdog = setTimeout(() => ctrl.abort(), WATCHDOG_MS)
      try {
        const token = getToken()
        const res = await fetch(`/api/v1/sites/${this.siteId}/live`, {
          headers: {
            Accept: 'text/event-stream',
            ...(token ? { Authorization: `Bearer ${token}` } : {}),
          },
          cache: 'no-store',
          signal: ctrl.signal,
        })
        // apiError also hands a 401 (expired session, idle-timeout reauth) to the app-wide handler.
        if (!res.ok) throw apiError(res, await res.json().catch(() => undefined))
        if (!res.body) throw new Error('empty stream')
        const reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
        let buf = ''
        for (;;) {
          const { value, done } = await reader.read()
          if (done) break
          clearTimeout(watchdog)
          watchdog = setTimeout(() => ctrl.abort(), WATCHDOG_MS)
          const parsed = parseSSE(buf + value)
          buf = parsed.rest
          for (const e of parsed.events) {
            if (e.event !== 'snapshot') continue
            this.set({
              snapshot: JSON.parse(e.data) as Realtime,
              status: 'live',
              receivedAt: Date.now(),
              error: undefined,
            })
            attempt = 0
          }
        }
        // A clean end (the server rotates streams every 10 min, or restarts): reconnect quickly.
      } catch (e) {
        if (this.stopped) return
        // Auth and access errors will not fix themselves by retrying.
        if (e instanceof ApiError && [401, 403, 404].includes(e.status)) {
          this.set({
            status: 'error',
            error: e.status === 404 ? t('Website or app not found') : t('Not allowed'),
          })
          return
        }
      } finally {
        clearTimeout(watchdog)
      }
      if (this.stopped) return
      this.set({ status: this.state.snapshot ? 'reconnecting' : 'connecting' })
      await new Promise<void>((resolve) => {
        const item = setTimeout(resolve, backoff(attempt++))
        this.wake = () => {
          clearTimeout(item)
          attempt = 0
          resolve()
        }
      })
      this.wake = undefined
    }
  }
}

const streams = new Map<number, Stream>()
const IDLE: LiveState = { status: 'connecting' }

function subscribe(siteId: number, listener: () => void): () => void {
  let s = streams.get(siteId)
  if (!s) {
    s = new Stream(siteId)
    streams.set(siteId, s)
  }
  clearTimeout(s.linger)
  s.listeners.add(listener)
  const stream = s
  return () => {
    stream.listeners.delete(listener)
    if (stream.listeners.size) return
    stream.linger = setTimeout(() => {
      stream.stop()
      streams.delete(siteId)
    }, LINGER_MS)
  }
}

/** The site's live state; the first subscriber opens the stream, the last one closes it. */
export function useRealtime(siteId: number | undefined): LiveState & { retry: () => void } {
  const sub = useCallback(
    (fn: () => void) => (siteId === undefined ? () => {} : subscribe(siteId, fn)),
    [siteId],
  )
  const state = useSyncExternalStore(sub, () =>
    siteId === undefined ? IDLE : (streams.get(siteId)?.state ?? IDLE),
  )
  const retry = useCallback(() => {
    if (siteId !== undefined) streams.get(siteId)?.retryNow()
  }, [siteId])
  return { ...state, retry }
}

/** Date.now(), refreshed every `ms` (relative times and the stale check). */
export function useNow(ms = 1000): number {
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    const item = setInterval(() => setNow(Date.now()), ms)
    return () => clearInterval(item)
  }, [ms])
  return now
}

/**
 * Throttles a polite live-region message (design-system §7: at most one announcement per `ms`).
 * Returns the text to render in the region; repeats of the same text are not re-announced.
 */
export function useThrottledAnnouncement(text: string, ms = 10_000): string {
  const [shown, setShown] = useState('')
  const [lastAt, setLastAt] = useState(0)
  useEffect(() => {
    if (!text || text === shown) return
    const wait = Math.max(0, lastAt + ms - Date.now())
    const item = setTimeout(() => {
      setShown(text)
      setLastAt(Date.now())
    }, wait)
    return () => clearTimeout(item)
  }, [text, shown, lastAt, ms])
  return shown
}

/** Test hook: closes every stream. */
export function closeAllStreams(): void {
  for (const s of streams.values()) {
    clearTimeout(s.linger)
    s.stop()
  }
  streams.clear()
}

/** Reconnects every open stream that gave up (after a successful reauth). */
export function retryAllStreams(): void {
  for (const s of streams.values()) s.retryNow()
}
