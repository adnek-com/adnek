// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from 'vitest'

const record = vi.fn((_o: Record<string, unknown>) => () => {})
vi.mock('rrweb', () => ({ record }))

const { endpoint, parts, startRecorder } = await import('./rec')
// The runtime's CompressionStream (the suite stubs it) and a Blob with stream(), which jsdom's lacks.
const NativeCompression = globalThis.CompressionStream
class StreamBlob {
  constructor(private parts: unknown[]) {}
  stream() {
    return new Response(this.parts.join('')).body
  }
}

let vid: string | undefined
beforeEach(() => {
  sessionStorage.clear()
  record.mockClear()
  vid = '0123456789abcdef'
  ;(window as unknown as { adnek: (...a: unknown[]) => void }).adnek = (c, cb) =>
    c === 'getVisitorId' && (cb as (v?: string) => void)(vid)
  vi.stubGlobal('CompressionStream', class {})
})

it('posts next to the event endpoint, in parts under the body limit', () => {
  expect(endpoint('https://a.example/api/event')).toBe('https://a.example/api/rec')
  expect(endpoint('https://m.example.com/e')).toBe('https://m.example.com/r')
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
