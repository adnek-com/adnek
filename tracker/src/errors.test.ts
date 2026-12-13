// @vitest-environment jsdom
// Error tracking (data-errors="true"): adnek.js buffers errors until adnek-errors.js takes them over and builds the
// exception events. One init per file, so these tests run in order against shared state.
import { beforeAll, expect, it, vi } from 'vitest'
import { initErrors, isError } from './errors'
import { init } from './tracker'

type adnek = ((...args: unknown[]) => void) & { q?: unknown[] }
const w = window as unknown as { adnek: adnek }
const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)

let total = 0 // exceptions sent on this page load

// The exception events sent since the last call.
async function sent() {
  const calls = beacon.mock.calls.slice()
  beacon.mockClear()
  const all = await Promise.all(calls.map(async ([, b]) => JSON.parse(await (b as Blob).text())))
  const ex = all.filter((p) => p.type === 'exception')
  total += ex.length
  return ex
}

const rejection = (reason: unknown) =>
  dispatchEvent(Object.assign(new Event('unhandledrejection'), { reason }))

beforeAll(() => {
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  s.dataset.errors = 'true'
  s.dataset.release = '2026.12.13+abc123'
  s.dataset.env = 'Staging'
  document.head.append(s)
  w.adnek = (...args: unknown[]) => {
    w.adnek.q = w.adnek.q || []
    w.adnek.q.push(args)
  }
})

it('buffers errors until adnek-errors.js takes them over, then sends them like every event', async () => {
  const queued = new RangeError('before the script loaded')
  w.adnek('exception', queued) // snippet queue
  init()
  expect(
    document.querySelector('script[src="https://analytics.example.com/adnek-errors.js"]'),
  ).not.toBeNull()
  expect(document.querySelector('script[src$="-ext.js"]')).toBeNull() // errors alone need no extension
  const early = new TypeError('x is undefined')
  dispatchEvent(new ErrorEvent('error', { error: early, message: early.message }))
  expect(await sent()).toEqual([]) // waiting for adnek-errors.js
  initErrors()
  const [a, b, ...rest] = await sent()
  expect(rest).toEqual([])
  expect(a).toMatchObject({
    site: 7,
    type: 'exception',
    name: 'RangeError',
    url: location.href,
    release: '2026.12.13+abc123',
    env: 'staging',
    props: { message: 'before the script loaded', fatal: '0' }, // manual: handled by default
  })
  expect(a.stack).toContain('before the script loaded')
  expect(b).toMatchObject({ name: 'TypeError', props: { message: 'x is undefined', fatal: '1' } })
})

it('sends unhandled rejections; a non-error reason by its keys, never its values', async () => {
  rejection(new SyntaxError('bad json'))
  rejection({ email: 'a@example.com', id: 4711 })
  const [err, obj] = await sent()
  expect(err).toMatchObject({ name: 'SyntaxError', props: { message: 'bad json', fatal: '1' } })
  expect(obj).toMatchObject({
    name: 'UnhandledRejection',
    props: { message: 'Object with keys: email, id', fatal: '1' },
  })
  expect(obj.stack).toBeUndefined()
})

it('drops noise, load errors and repeats of the same error', async () => {
  const ext = new Error('cannot read x')
  ext.stack = 'Error: cannot read x\n    at f (chrome-extension://abcdef/content.js:1:2)'
  dispatchEvent(new ErrorEvent('error', { error: ext }))
  dispatchEvent(new ErrorEvent('error', { error: new Error('ResizeObserver loop limit exceeded') }))
  dispatchEvent(new ErrorEvent('error', { message: 'Script error.' })) // cross-origin: no error object
  dispatchEvent(new Event('error')) // not an ErrorEvent
  w.adnek('exception', new TypeError('Cannot redefine property: ethereum'))
  const loop = () => new Error('in a loop')
  for (let i = 0; i < 3; i++) w.adnek('exception', loop())
  const all = await sent()
  expect(all.map((p) => p.props.message)).toEqual(['in a loop'])
})

it('appends causes and aggregated errors, stops at cycles and recognises errors of other realms', async () => {
  // ES2022 cause and ES2021 AggregateError, beyond the tracker's ES2020 lib.
  const caused = (m: string, cause: unknown) => Object.assign(new Error(m), { cause })
  const Agg = (globalThis as unknown as { AggregateError: new (e: Error[], m: string) => Error })
    .AggregateError
  const root = new Error('request failed')
  const mid = caused('timeout', root)
  Object.assign(root, { cause: mid }) // a cycle
  w.adnek('exception', caused('save failed', mid))
  w.adnek('exception', new Agg([new TypeError('one'), new RangeError('two')], 'all failed'))
  const frame = document.createElement('iframe')
  document.body.append(frame)
  const Foreign = (frame.contentWindow as unknown as { Error: ErrorConstructor }).Error
  const foreign = new Foreign('from the iframe')
  expect(foreign instanceof Error).toBe(false)
  expect(isError(foreign)).toBe(true)
  w.adnek('exception', foreign, { handled: false, props: { area: 'checkout', 'bad key!': 1 } })
  const [chain, agg, other] = await sent()
  expect(chain.stack).toContain('\nCaused by: Error: timeout\n')
  expect(chain.stack).toContain('\nCaused by: Error: request failed\n')
  expect(chain.stack.split('Caused by:')).toHaveLength(3) // the cycle back to mid is not followed
  expect(agg).toMatchObject({ name: 'AggregateError', props: { message: 'all failed' } })
  expect(agg.stack).toContain('Caused by: TypeError: one')
  expect(agg.stack).toContain('Caused by: RangeError: two')
  expect(other).toMatchObject({
    name: 'Error',
    props: { message: 'from the iframe', fatal: '1', area: 'checkout' },
  })
  expect(other.props['bad key!']).toBeUndefined()
})

it('cuts long stacks and messages and names thrown non-errors', async () => {
  const deep = new Error('x'.repeat(300))
  deep.stack = Array.from(
    { length: 80 },
    (_, i) => `    at f${i} (https://example.com/a.js:${i}:1)`,
  ).join('\n')
  w.adnek('exception', deep)
  w.adnek('exception', 'just a string')
  const [d, s] = await sent()
  expect(d.props.message).toHaveLength(256)
  expect(d.stack.split('\n')).toHaveLength(50)
  expect(s).toMatchObject({ name: 'NonError', props: { message: 'just a string', fatal: '0' } })
  expect(s.stack).toBeUndefined()
})

it('sends at most 10 exceptions per page load, SPA navigations included', async () => {
  expect(total).toBe(10) // the tests above
  history.pushState({}, '', '/next')
  for (let i = 0; i < 5; i++) w.adnek('exception', new Error(`late ${i}`))
  expect(await sent()).toEqual([])
})
