import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { renderHook, waitFor } from '@testing-library/react'
import { createElement, type ReactNode } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { api } from '@/lib/api/client'
import {
  currencyForRegion,
  normalizeDomain,
  siteErrors,
  timeZoneOptions,
  useTrashSite,
} from './sites-api'

vi.mock('@/lib/api/client', async (orig) => {
  const m = await orig<typeof import('@/lib/api/client')>()
  return { ...m, api: { ...m.api, POST: vi.fn() } }
})

describe('useTrashSite', () => {
  it('moves the site to the trash and drops it from the cached list', async () => {
    vi.mocked(api.POST).mockResolvedValue({ response: { ok: true, status: 204 } } as never)
    const qc = new QueryClient()
    qc.setQueryData(['sites'], { sites: [{ id: 1 }, { id: 2 }] })
    const refetch = vi.spyOn(qc, 'invalidateQueries')
    const wrapper = ({ children }: { children: ReactNode }) =>
      createElement(QueryClientProvider, { client: qc }, children)
    const { result } = renderHook(() => useTrashSite({ id: 1, org_id: 7, name: 'Shop' }), {
      wrapper,
    })
    result.current.mutate()
    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(api.POST).toHaveBeenCalledWith('/api/v1/sites/{id}/trash', {
      params: { path: { id: 1 } },
      body: { confirm_name: 'Shop' },
    })
    expect(qc.getQueryData(['sites'])).toEqual({ sites: [{ id: 2 }] })
    expect(refetch).toHaveBeenCalledWith({ queryKey: ['org', 7, 'trash'] })
  })
})

describe('normalizeDomain', () => {
  it('reduces URLs to the host the API stores', () => {
    expect(normalizeDomain('  Shop.Example.COM ')).toBe('shop.example.com')
    expect(normalizeDomain('https://shop.example.com:8443/a?b')).toBe('shop.example.com')
    expect(normalizeDomain('bücher.de')).toBe('xn--bcher-kva.de')
    expect(normalizeDomain('example.com.')).toBe('example.com')
    expect(normalizeDomain('[2001:db8::1]')).toBe('2001:db8::1')
  })
  it('rejects what is not a host', () => {
    for (const bad of ['', '  ', 'exa mple.com', 'https://', 'user:pw@example.com']) {
      expect(normalizeDomain(bad)).toBeNull()
    }
  })
})

describe('siteErrors', () => {
  const ok = { name: 'Shop', domain: 'shop.example', timezone: 'Europe/Berlin', currency: 'EUR' }
  it('accepts a valid form', () => expect(siteErrors(ok)).toEqual({}))
  it('reports each invalid field', () => {
    const e = siteErrors({ name: ' ', domain: 'a b', timezone: '', currency: 'EURO' })
    expect(Object.keys(e).sort()).toEqual(['currency', 'domain', 'name', 'timezone'])
  })
})

describe('defaults', () => {
  it('picks the currency of the region', () => {
    expect(currencyForRegion('DE')).toBe('EUR')
    expect(currencyForRegion('US')).toBe('USD')
    expect(currencyForRegion('CH')).toBe('CHF')
    expect(currencyForRegion('')).toBe('EUR')
  })
  it('lists UTC and a stored zone the browser lacks', () => {
    const zones = timeZoneOptions('Etc/Unknown').map((o) => o.value)
    expect(zones).toContain('UTC')
    expect(zones).toContain('Etc/Unknown')
    expect(zones).toContain('Europe/Berlin')
  })
})
