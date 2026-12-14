// A local HTTP server plays the ingest endpoint; replies are scripted per test.
import { createServer, request as httpRequest, type IncomingMessage } from 'node:http'
import type { AddressInfo } from 'node:net'
import { afterAll, beforeAll, beforeEach, expect, it, vi } from 'vitest'
import { createAdnek, type RequestLike } from './index'

type Got = { path?: string; auth?: string; body: Record<string, unknown>[] }
let got: Got[] = []
let replies: { status: number; body?: string; headers?: Record<string, string> }[] = []
let endpoint = ''
const server = createServer((req, res) => {
  let data = ''
  req.on('data', (c) => (data += c))
  req.on('end', () => {
    got.push({ path: req.url, auth: req.headers.authorization, body: JSON.parse(data) })
    const r = replies.shift() ?? { status: 202 }
    res.writeHead(r.status, r.headers).end(r.body)
  })
})

beforeAll(async () => {
  await new Promise<void>((r) => server.listen(0, '127.0.0.1', r))
  endpoint = `http://127.0.0.1:${(server.address() as AddressInfo).port}/base`
})
afterAll(() => server.close())
beforeEach(() => {
  got = []
  replies = []
})

const make = (o = {}) =>
  createAdnek({ endpoint, token: 'adks_test', site: 7, release: 'v1', env: 'Production', ...o })

const req = (headers: Record<string, string> = {}): RequestLike => ({
  url: '/users/42?token=secret#x',
  headers: { host: 'shop.example.com', 'user-agent': 'Mozilla/5.0 test', ...headers },
  socket: { remoteAddress: '::ffff:203.0.113.9' },
})

it('sends an exception with the request URL without query, visitor IP and UA, release and env', async () => {
  const adnek = make()
  const err = new TypeError('cannot read id', { cause: new Error('db down') })
  adnek.captureException(err, {
    req: req({ cookie: 'sid=1', 'x-forwarded-for': '198.51.100.1' }),
    handled: false,
    route: '/users/:id',
    props: { status: 500 },
  })
  await adnek.flush()
  expect(got).toHaveLength(1)
  expect(got[0].path).toBe('/base/api/v1/ingest/events')
  expect(got[0].auth).toBe('Bearer adks_test')
  const [ev] = got[0].body
  expect(ev).toMatchObject({
    site: 7,
    type: 'exception',
    name: 'TypeError',
    url: 'http://shop.example.com/users/42',
    route: '/users/:id',
    release: 'v1',
    env: 'production',
    ip: '203.0.113.9', // the socket: X-Forwarded-For only with trustProxy
    ua: 'Mozilla/5.0 test',
    props: { message: 'cannot read id', fatal: '1', status: '500' },
  })
  expect(ev.stack).toContain('Caused by: Error: db down')
  expect(Date.now() - (ev.ts as number)).toBeLessThan(5000)
  expect(JSON.stringify(ev)).not.toContain('sid=1')
  expect(ev.dnt).toBeUndefined()
  // The form the collector keeps (event.CleanSDK): <name>/<version>, the version starting with a digit.
  expect(ev.sdk).toBe(`node/${(await import('../package.json')).version}`)
  expect(ev.sdk).toMatch(/^[a-z][a-z0-9-]{0,19}\/[0-9][0-9A-Za-z.+-]*$/)
})

it('trusts X-Forwarded-For only when asked, honours DNT and names non-errors', async () => {
  const adnek = make({ trustProxy: true, url: 'https://worker.example.com/' })
  // The client sent a forged entry; the proxy appended the address it saw.
  adnek.captureException('boom', {
    req: req({ 'x-forwarded-for': '203.0.113.66, 198.51.100.1', 'sec-gpc': '1' }),
  })
  adnek.captureException({ code: 1, user: 'x' })
  await adnek.flush()
  const [a, b] = got[0].body
  expect(a).toMatchObject({
    ip: '198.51.100.1',
    dnt: true,
    name: 'NonError',
    props: { message: 'boom', fatal: '0' },
  })
  expect(b).toMatchObject({
    url: 'https://worker.example.com/',
    props: { message: 'Object with keys: code, user' },
  })
  expect(b.ip).toBeUndefined()
})

it('counts trusted proxies from the right and prefers req.ip of Express with trust proxy', async () => {
  const two = make({ trustProxy: 2 })
  two.captureException(new Error('cdn'), {
    req: req({ 'x-forwarded-for': '203.0.113.66, 198.51.100.7, 10.0.0.1' }),
  })
  two.captureException(new Error('direct'), { req: req({ 'x-forwarded-for': '198.51.100.8' }) })
  await two.flush()
  expect(got[0].body.map((e) => e.ip)).toEqual(['198.51.100.7', '198.51.100.8'])
  const express = make()
  const app = { get: (k: string) => k === 'trust proxy' && 'loopback' }
  express.captureException(new Error('x'), {
    req: { ...req({ 'x-forwarded-for': '198.51.100.1' }), ip: '198.51.100.9', app },
  })
  await express.flush()
  expect(got[1].body[0].ip).toBe('198.51.100.9')
})

it('batches up to 50 events per request and flushes on its own', async () => {
  const adnek = make({ flushInterval: 20 })
  for (let i = 0; i < 60; i++) adnek.captureException(new Error(`e${i}`))
  await vi.waitFor(() => expect(got.map((g) => g.body.length).sort()).toEqual([10, 50]))
})

it('drops only the invalid events of a 400 and retries 429 and 5xx', async () => {
  const adnek = make()
  replies = [
    { status: 400, body: JSON.stringify({ invalid: [{ index: 1, detail: 'bad' }] }) },
    { status: 429, headers: { 'Retry-After': '0' } },
    { status: 503 },
    { status: 202 },
  ]
  for (const m of ['a', 'b', 'c']) adnek.captureException(new Error(m))
  await adnek.flush()
  expect(got.map((g) => g.body.map((e) => (e.props as { message: string }).message))).toEqual([
    ['a', 'b', 'c'],
    ['a', 'c'],
    ['a', 'c'],
    ['a', 'c'],
  ])
  // Every event has its own UUID v4, the same in each retry, so the server stores it once.
  const eids = got.map((g) => g.body.map((e) => e.eid))
  expect(eids[0][0]).toMatch(
    /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/,
  )
  expect(new Set(eids[0]).size).toBe(3)
  expect(eids.slice(1)).toEqual([1, 2, 3].map(() => [eids[0][0], eids[0][2]]))
})

it('never throws and gives up when the endpoint is unreachable', async () => {
  const adnek = createAdnek({ endpoint: 'http://127.0.0.1:1', token: 't', site: 7 })
  const hostile = {
    get message(): string {
      throw new Error('getter')
    },
  }
  expect(() => adnek.captureException(hostile)).not.toThrow()
  adnek.captureException(new Error('lost'))
  await expect(adnek.flush()).resolves.toBeUndefined() // after 3 retries (1, 2, 4 s)
  const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
  replies = [{ status: 401 }]
  const ok = make()
  ok.captureException(new Error('x'))
  await ok.flush()
  expect(warn).toHaveBeenCalledTimes(1)
  warn.mockRestore()
}, 20_000)

it('retry waits do not keep the process alive and the exit flush makes one attempt', async () => {
  const timers: [number | undefined, NodeJS.Timeout][] = []
  const real = globalThis.setTimeout
  const spy = vi.spyOn(globalThis, 'setTimeout').mockImplementation(((
    fn: () => void,
    ms?: number,
  ) => {
    const t = real(fn, ms)
    timers.push([ms, t])
    return t
  }) as typeof setTimeout)
  replies = [{ status: 503, headers: { 'Retry-After': '1' } }]
  const adnek = make({ flushInterval: 60_000 })
  adnek.captureException(new Error('retried'))
  const done = adnek.flush()
  await vi.waitFor(() => expect(got).toHaveLength(1))
  await vi.waitFor(() => expect(timers.find(([ms]) => ms === 1000)?.[1].hasRef()).toBe(false)) // Retry-After: 1
  spy.mockRestore()
  await done
  expect(got).toHaveLength(2)

  got = []
  replies = [{ status: 503, headers: { 'Retry-After': '0' } }]
  adnek.captureException(new Error('on exit'))
  process.emit('beforeExit', 0)
  await vi.waitFor(() => expect(got).toHaveLength(1))
  await new Promise((r) => setTimeout(r, 300))
  expect(got).toHaveLength(1) // no retry on the way out
})

it('Express middleware reports 5xx errors with the route and passes every error on', async () => {
  const adnek = make()
  const next = vi.fn()
  const r = { ...req(), baseUrl: '/api', route: { path: '/users/:id' }, protocol: 'https' }
  adnek.expressErrorHandler(new Error('db'), r, {}, next)
  adnek.expressErrorHandler(Object.assign(new Error('nope'), { status: 404 }), r, {}, next)
  expect(next).toHaveBeenCalledTimes(2)
  await adnek.flush()
  expect(got[0].body).toHaveLength(1)
  expect(got[0].body[0]).toMatchObject({
    url: 'https://shop.example.com/users/42',
    route: '/api/users/:id',
    props: { message: 'db', fatal: '1', status: '500' },
  })
})

it('Fastify onError reports with the route template and a real IncomingMessage', async () => {
  const adnek = make()
  const app = createServer((raw: IncomingMessage, res) => {
    void adnek
      .fastifyOnError(
        { raw, routeOptions: { url: '/items/:id' } },
        {},
        Object.assign(new Error('x'), { statusCode: 502 }),
      )
      .then(() => res.end())
  })
  await new Promise<void>((r) => app.listen(0, '127.0.0.1', r))
  const port = (app.address() as AddressInfo).port
  await new Promise((r) =>
    httpRequest(
      { port, host: '127.0.0.1', path: '/items/9?q=1', headers: { 'User-Agent': 'UA' } },
      r,
    ).end(),
  )
  app.close()
  await adnek.flush()
  expect(got[0].body[0]).toMatchObject({
    url: `http://127.0.0.1:${port}/items/9`,
    route: '/items/:id',
    ip: '127.0.0.1',
    ua: 'UA',
    props: { status: '502' },
  })
})

it('captureUncaught reports and leaves the decision to other listeners', async () => {
  const adnek = make()
  const exit = vi.spyOn(process, 'exit').mockImplementation(() => undefined as never)
  const other = () => {}
  process.on('unhandledRejection', other) // e.g. the test runner's own
  const off = adnek.captureUncaught()
  process.emit('unhandledRejection', new RangeError('late'), Promise.resolve())
  off()
  process.off('unhandledRejection', other)
  await adnek.flush()
  expect(got[0].body[0]).toMatchObject({ name: 'RangeError', props: { fatal: '1' } })
  expect(exit).not.toHaveBeenCalled()
  exit.mockRestore()
})
