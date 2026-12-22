import { act, renderHook, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { type ApiError, setApiErrorHandler } from './api/client'
import { clearToken, setToken } from './auth'
import {
  backoff,
  closeAllStreams,
  parseSSE,
  useRealtime,
  useThrottledAnnouncement,
} from './realtime'

describe('parseSSE', () => {
  it('splits complete frames and keeps the partial rest', () => {
    const { events, rest } = parseSSE(
      ': keep-alive\n\nevent: snapshot\ndata: {"a":1}\n\nevent: snap',
    )
    expect(events).toEqual([{ event: 'snapshot', data: '{"a":1}' }])
    expect(rest).toBe('event: snap')
  })
  it('handles CRLF, multi-line data and the default event name', () => {
    expect(parseSSE('data: a\r\ndata: b\r\n\r\n').events).toEqual([
      { event: 'message', data: 'a\nb' },
    ])
  })
})

describe('backoff', () => {
  it('doubles from 1 s and caps at 30 s, with jitter', () => {
    expect(backoff(0, () => 0.5)).toBe(1000)
    expect(backoff(3, () => 0.5)).toBe(8000)
    expect(backoff(10, () => 0.5)).toBe(30_000)
    expect(backoff(0, () => 0)).toBe(800)
    expect(backoff(0, () => 1)).toBe(1200)
  })
})

function sseResponse(frames: string[]): Response {
  const enc = new TextEncoder()
  const body = new ReadableStream<Uint8Array>({
    start(c) {
      for (const f of frames) c.enqueue(enc.encode(f))
      // Left open: a live stream does not end.
    },
  })
  return new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } })
}

describe('useRealtime', () => {
  afterEach(() => {
    closeAllStreams()
    vi.unstubAllGlobals()
    clearToken()
  })

  it('reads snapshots with the bearer token and shares one stream per site', async () => {
    setToken('adk_test')
    const snap = { visitors_now: 12, feed: [], minutes: [], top_pages: [], top_channels: [] }
    const fetchMock = vi.fn(async () =>
      sseResponse([
        `event: snapshot\ndata: ${JSON.stringify(snap).slice(0, 10)}`,
        `${JSON.stringify(snap).slice(10)}\n\n`,
      ]),
    )
    vi.stubGlobal('fetch', fetchMock)
    const a = renderHook(() => useRealtime(7))
    const b = renderHook(() => useRealtime(7))
    await waitFor(() => expect(a.result.current.status).toBe('live'))
    expect(a.result.current.snapshot?.visitors_now).toBe(12)
    expect(b.result.current.snapshot?.visitors_now).toBe(12)
    expect(fetchMock).toHaveBeenCalledTimes(1)
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit]
    expect(url).toBe('/api/v1/sites/7/live')
    expect((init.headers as Record<string, string>).Authorization).toBe('Bearer adk_test')
  })

  it('gives up on 404 instead of retrying', async () => {
    const fetchMock = vi.fn(async () => new Response('{}', { status: 404 }))
    vi.stubGlobal('fetch', fetchMock)
    const { result } = renderHook(() => useRealtime(9))
    await waitFor(() => expect(result.current.status).toBe('error'))
    expect(result.current.error).toBe('Website or app not found')
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('reconnects on Retry after giving up, and reports a 401 to the app-wide handler', async () => {
    const seen: ApiError[] = []
    setApiErrorHandler((e) => seen.push(e))
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response('{"type":"reauth_required","detail":"confirm"}', { status: 401 }),
      )
      .mockResolvedValue(sseResponse([`event: snapshot\ndata: {"visitors_now":3}\n\n`]))
    vi.stubGlobal('fetch', fetchMock)
    const { result } = renderHook(() => useRealtime(11))
    await waitFor(() => expect(result.current.status).toBe('error'))
    expect(seen.map((e) => [e.status, e.type])).toEqual([[401, 'reauth_required']])
    act(() => result.current.retry())
    await waitFor(() => expect(result.current.status).toBe('live'))
    expect(result.current.snapshot?.visitors_now).toBe(3)
    expect(fetchMock).toHaveBeenCalledTimes(2)
    setApiErrorHandler(() => {})
  })
})

describe('useThrottledAnnouncement', () => {
  it('announces at most once per interval and only the latest text', () => {
    vi.useFakeTimers()
    const { result, rerender } = renderHook(({ t }) => useThrottledAnnouncement(t, 10_000), {
      initialProps: { t: '1 visitor now' },
    })
    act(() => vi.advanceTimersByTime(0))
    expect(result.current).toBe('1 visitor now')
    rerender({ t: '2 visitors now' })
    act(() => vi.advanceTimersByTime(5_000))
    rerender({ t: '3 visitors now' })
    act(() => vi.advanceTimersByTime(4_000))
    expect(result.current).toBe('1 visitor now')
    act(() => vi.advanceTimersByTime(1_000))
    expect(result.current).toBe('3 visitors now')
    vi.useRealTimers()
  })
})
