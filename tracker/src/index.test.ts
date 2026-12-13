// @vitest-environment jsdom
// The npm package: options instead of data- attributes, typed commands, calls before init() queued. Separate file:
// init() runs once per file.
import { expect, it, vi } from 'vitest'
import { consent, event, getVisitorId, init, setUserId } from './index'

it('starts from options, replays early calls and runs without a script tag', async () => {
  const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  event('early', { value: 2, props: { plan: 'pro' } }) // before init: queued
  setUserId('u-1')
  expect(getVisitorId()).toBeUndefined()
  init({ site: 7, api: 'https://m.example.com/e', requireConsent: true, domains: ['example.com'] })
  expect(document.querySelector('script')).toBeNull() // nothing injected, no extension script
  expect(beacon).not.toHaveBeenCalled() // requireConsent: held until consent
  consent(true)
  const sent = await Promise.all(
    beacon.mock.calls.map(async ([url, b]) => [url, JSON.parse(await (b as Blob).text())]),
  )
  expect(sent.map(([url]) => url)).toEqual(['https://m.example.com/e', 'https://m.example.com/e'])
  expect(sent.map(([, p]) => p.type)).toEqual(['event', 'pageview'])
  expect(sent[0][1]).toMatchObject({ site: 7, name: 'early', value: 2, props: { plan: 'pro' } })
  expect(getVisitorId()).toMatch(/^[0-9a-f]{16}$/)
})
