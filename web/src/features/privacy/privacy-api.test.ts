import { describe, expect, it, vi } from 'vitest'
import {
  inSentence,
  OPT_OUT_SNIPPET,
  PRIVACY_LISTS,
  retentionConsequence,
  validIPRange,
} from './privacy-api'

describe('privacy', () => {
  it('keeps acronyms in the list buttons’ accessible names (“Add URL parameters…”)', () => {
    const { hosts, ips, uas, params } = PRIVACY_LISTS
    expect([hosts, ips, uas, params].map((l) => inSentence(l.label))).toEqual([
      'allowed hosts',
      'IP addresses',
      'user agents',
      'URL parameters',
    ])
  })

  it('accepts IP addresses and CIDR ranges like the API', () => {
    for (const ok of ['203.0.113.7', '10.0.0.0/8', '2001:db8::/32', '::1', '10.1.2.3/32'])
      expect(validIPRange(ok), ok).toBe(true)
    for (const bad of [
      '10.0.0.300',
      '10.0.0.0/33',
      'host.example',
      '2001:db8::/129',
      '1.2.3.4/8/9',
    ])
      expect(validIPRange(bad), bad).toBe(false)
  })

  it('validates list entries like the API', () => {
    const { hosts, ips, uas, params } = PRIVACY_LISTS
    expect(ips.validate('10.0.0.0/8')).toBeUndefined()
    expect(ips.validate('nope')).toContain('Not an IP address')
    expect(params.validate('gclid')).toBeUndefined()
    expect(params.validate('utm_source')).toContain('campaign')
    expect(params.validate('a=b')).toContain('Not a parameter name')
    expect(uas.validate('UptimeRobot')).toBeUndefined()
    expect(uas.validate('x'.repeat(201))).toContain('200 characters')
    expect(hosts.validate('staging.example.com')).toBeUndefined()
    expect(hosts.validate('localhost')).toBeUndefined()
    expect(hosts.validate('user@example.com')).toContain('Not a host name')
    expect([hosts.max, ips.max, uas.max, params.max]).toEqual([50, 100, 50, 50])
  })

  it('explains retention in plain language', () => {
    expect(retentionConsequence(25)).toBe(
      'Data older than 25 months is deleted daily. Deleted data cannot be restored.',
    )
    expect(retentionConsequence(0)).toBe('Data is kept until you delete the website or app.')
  })

  it('opt-out snippet reads the tracking host’s state and queues optout/optin', async () => {
    const fetchMock = vi.fn(() =>
      Promise.resolve(new Response('{"opted_out":true}', { status: 200 })),
    )
    vi.stubGlobal('fetch', fetchMock)
    const tag = document.createElement('script')
    tag.src = 'https://analytics.example.com/adnek.js'
    tag.dataset.site = '1'
    document.head.append(tag)
    const [html, script] = OPT_OUT_SNIPPET.split('<script>')
    document.body.innerHTML = html ?? ''
    new Function((script ?? '').replace('</script>', ''))()
    const box = document.getElementById('adnek-optout-box') as HTMLInputElement
    const status = document.getElementById('adnek-optout-status') as HTMLElement
    expect(fetchMock).toHaveBeenCalledWith(new URL('https://analytics.example.com/api/optout'), {
      credentials: 'include',
    })
    await vi.waitFor(() => expect(box.checked).toBe(false))
    expect(status.textContent).toContain('opted out')
    box.click()
    const w = window as unknown as { adnek: { q: ArrayLike<unknown>[] } }
    expect(Array.from(w.adnek.q, (a) => Array.from(a))).toEqual([['optin']])
    expect(status.textContent).toContain('counted anonymously')
    tag.remove()
    vi.unstubAllGlobals()
  })
})
