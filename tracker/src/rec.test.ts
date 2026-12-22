// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from 'vitest'

const record = vi.fn((_o: Record<string, unknown>) => () => {})
vi.mock('rrweb', () => ({ record }))

const { endpoint, parts, startRecorder, storedGzip } = await import('./rec')
// The runtime's CompressionStream (the suite stubs it) and a Blob with stream(), which jsdom's lacks.
const NativeCompression = globalThis.CompressionStream
class StreamBlob {
  constructor(private parts: unknown[]) {}
  stream() {
    return new Response(this.parts.join('')).body
  }
}

let vid: string | undefined
let page: string
beforeEach(() => {
  sessionStorage.clear()
  record.mockClear()
  vid = '0123456789abcdef'
  page = 'https://a.example/workouts/:id?token=s3cret'
  ;(window as unknown as { adnek: (...a: unknown[]) => void }).adnek = (c, cb) =>
    c === 'getVisitorId'
      ? (cb as (v?: string) => void)(vid)
      : c === 'getPage' && (cb as (u: string) => void)(page)
  vi.stubGlobal('CompressionStream', class {})
})

it('posts next to the event endpoint, in parts under the body limit', () => {
  expect(endpoint('https://a.example/api/event')).toBe('https://a.example/api/rec')
  expect(endpoint('https://m.example.com/e')).toBe('https://m.example.com/r')
  expect(endpoint('https://m.example.com/e?key=adkw_x')).toBe('https://m.example.com/r?key=adkw_x')
  expect(parts(new Uint8Array(130001)).map((p) => p.length)).toEqual([60000, 60000, 10001])
})

it('records only consented visitors in the sample, masked, never with Do Not Track', () => {
  vid = undefined
  expect(startRecorder({ recordings: '100' }, 'https://a.example/api/event', 1)).toBe(false)
  vid = '0123456789abcdef'
  expect(startRecorder({ recordings: '0' }, 'https://a.example/api/event', 1)).toBe(false)
  // The sample decision holds for the tab: the next page load is not recorded either.
  expect(startRecorder({ recordings: '100' }, 'https://a.example/api/event', 1)).toBe(false)
  sessionStorage.clear()
  Object.defineProperty(navigator, 'doNotTrack', { value: '1', configurable: true })
  expect(startRecorder({ recordings: '100' }, 'https://a.example/api/event', 1)).toBe(false)
  Object.defineProperty(navigator, 'doNotTrack', { value: null, configurable: true })
  expect(record).not.toHaveBeenCalled()

  expect(startRecorder({ recordings: '100' }, 'https://a.example/api/event', 1)).toBe(true)
  const o = record.mock.calls[0][0]
  expect(o).toMatchObject({
    maskAllInputs: true,
    maskTextSelector: '*',
    blockSelector: '[data-adnek-block]',
    recordCanvas: false,
  })
  sessionStorage.clear()
  startRecorder({ recordings: '100', recordingsText: 'true' }, 'https://a.example/api/event', 1)
  expect(record.mock.calls[1][0].maskTextSelector).toBe('[data-adnek-mask]')
})

it('stops for good when the collector answers anything but 202 (403: not recorded)', async () => {
  vi.useFakeTimers()
  vi.stubGlobal('CompressionStream', NativeCompression)
  vi.stubGlobal('Blob', StreamBlob)
  const stop = vi.fn()
  record.mockImplementationOnce((o) => {
    ;(o.emit as (e: unknown) => void)({ type: 2, timestamp: 1 })
    return stop
  })
  const fetch = vi.fn(async () => new Response(null, { status: 403 }))
  vi.stubGlobal('fetch', fetch)
  expect(startRecorder({ recordings: '100' }, 'https://a.example/api/event', 1)).toBe(true)
  await vi.advanceTimersByTimeAsync(10e3)
  await vi.waitFor(() => expect(stop).toHaveBeenCalled())
  expect(fetch).toHaveBeenCalledWith(
    'https://a.example/api/rec',
    expect.objectContaining({ credentials: 'include' }),
  )
  expect(JSON.parse(sessionStorage.getItem('adnek_rec') || '{}').on).toBe(false)
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

it('wraps text in a gzip stream synchronously (stored blocks), readable by any gunzip', async () => {
  for (const s of ['', '[{"type":2}]', `["${'ä€'.repeat(40000)}"]`]) {
    const z = storedGzip(s)
    expect([z[0], z[1]]).toEqual([0x1f, 0x8b]) // the collector checks the gzip magic
    const out = await new Response(
      new Response(z).body?.pipeThrough(new DecompressionStream('gzip')),
    ).text()
    expect(out).toBe(s)
  }
})

it('uploads the snapshot at once and the rest synchronously when the page goes away', async () => {
  vi.stubGlobal('CompressionStream', NativeCompression)
  vi.stubGlobal('Blob', StreamBlob)
  let emit: (e: unknown) => void = () => {}
  const meta = { type: 4, timestamp: 1, data: { href: 'https://a.example/workouts/7f3a' } }
  record.mockImplementationOnce((o) => {
    emit = o.emit as (e: unknown) => void
    emit(meta)
    emit({ type: 2, timestamp: 1 })
    return () => {}
  })
  const fetch = vi.fn(async (_u: string, _o: RequestInit) => new Response(null, { status: 202 }))
  vi.stubGlobal('fetch', fetch)
  expect(startRecorder({ recordings: '100' }, 'https://a.example/api/event', 1)).toBe(true)
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(1)) // seq 0, the full snapshot, before any interval
  emit({ type: 3, timestamp: 900 })
  dispatchEvent(new Event('pagehide'))
  // No await in between: the keepalive request starts while the page is still there.
  expect(fetch).toHaveBeenCalledTimes(2)
  expect(fetch.mock.calls[1][1]).toMatchObject({ keepalive: true, credentials: 'include' })
  // The tracker's current (masked) page, in the upload and in the recording's page loads.
  const body = (n: number) =>
    (fetch.mock.calls[n][1].body as unknown as { parts: string[] }).parts.map(String)
  expect(JSON.parse(body(1)[0]).url).toBe('https://a.example/workouts/:id?token=s3cret') // the collector strips it
  expect(meta.data.href).toBe('https://a.example/workouts/:id') // the gzip data keeps no query string
  vi.unstubAllGlobals()
})

it('keeps no query string or fragment in the page loads, also when it falls back to the location', async () => {
  vi.stubGlobal('CompressionStream', NativeCompression)
  vi.stubGlobal('Blob', StreamBlob)
  page = '' // no pageview yet: the recorder reads location.href
  history.replaceState(null, '', '/login#access_token=s3cret') // a fragment without a query
  const meta = { type: 4, timestamp: 1, data: { href: '' } }
  record.mockImplementationOnce((o) => {
    const emit = o.emit as (e: unknown) => void
    emit(meta)
    emit({ type: 2, timestamp: 1 })
    return () => {}
  })
  const fetch = vi.fn(async (_u: string, _o: RequestInit) => new Response(null, { status: 202 }))
  vi.stubGlobal('fetch', fetch)
  expect(startRecorder({ recordings: '100' }, 'https://a.example/api/event', 1)).toBe(true)
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(1))
  expect(meta.data.href).toBe(`${location.origin}/login`)
  vi.unstubAllGlobals()
})
