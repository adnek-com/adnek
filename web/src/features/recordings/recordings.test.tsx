import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api/client'
import { pageChanges, type Recording } from './recordings-api'
import { RecordingsPage } from './recordings-page'

const nav = vi.hoisted(() => ({ navigate: vi.fn(), search: {} as Record<string, unknown> }))
vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => nav.navigate,
  useSearch: () => nav.search,
  Link: ({ children, ...p }: { children: React.ReactNode; 'aria-label'?: string }) => (
    <a href="/r" aria-label={p['aria-label']}>
      {children}
    </a>
  ),
}))
vi.mock('@/features/report/site-toolbar', () => ({
  SiteToolbar: ({ title }: { title: string }) => <h1>{title}</h1>,
}))
const ctx = vi.hoisted(() => ({ features: ['recordings'] }))
vi.mock('@/features/report/site-context', () => ({
  useSite: () => ({
    site: {
      id: 1,
      name: 'Shop',
      timezone: 'UTC',
      visitor_log_enabled: true,
      features: ctx.features,
    },
    period: { from: '2026-12-01', to: '2026-12-10' },
    chips: [],
  }),
}))

const ok = (data: unknown) => Promise.resolve({ data, error: undefined, response: new Response() })

const rec: Recording = {
  id: '6f1c2d3e-4a5b-4c6d-8e7f-0123456789ab',
  start: '2026-12-10T14:02:00Z',
  duration: 95,
  pages: 2,
  paths: ['/', '/cart'],
  bytes: 1000,
}

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  qc.setQueryData(['me'], {
    credential_type: 'session',
    user: { id: 1 },
    orgs: [{ id: 1, name: 'Acme', role: 'admin', permissions: ['visits:read', 'sites:manage'] }],
  })
  return render(
    <QueryClientProvider client={qc}>
      <TooltipProvider>
        <RecordingsPage />
      </TooltipProvider>
    </QueryClientProvider>,
  )
}

describe('recordings list', () => {
  beforeEach(() => {
    ctx.features = ['recordings']
    nav.search = {}
    vi.restoreAllMocks()
  })

  it('lists recordings with their pages and passes the minimums', async () => {
    nav.search = { dur: 30 }
    const get = vi.spyOn(api, 'GET').mockImplementation((() => ok({ recordings: [rec] })) as never)
    renderPage()
    const list = await screen.findByRole('list', { name: 'Recordings, newest first' })
    expect(
      within(list).getByRole('link', { name: /^Watch the recording at .*2 pages$/ }),
    ).toBeTruthy()
    expect(within(list).getByText('/cart')).toBeTruthy()
    expect(within(list).getByText('Its visit is no longer stored.')).toBeTruthy()
    expect(get.mock.calls[0]?.[1]).toMatchObject({ params: { query: { min_duration: 30 } } })
  })

  it('says how to turn recordings on when the feature is off', async () => {
    ctx.features = []
    vi.spyOn(api, 'GET').mockImplementation((() => ok({ recordings: [] })) as never)
    renderPage()
    expect(await screen.findByText('Session recordings are off')).toBeTruthy()
  })

  it('says why a cookieless website records nothing although the feature is on', async () => {
    vi.spyOn(api, 'GET').mockImplementation(((path: string) =>
      ok(path.endsWith('/privacy') ? { consent_mode: 'cookieless' } : { recordings: [] })) as never)
    renderPage()
    expect(await screen.findByText(/the consent mode is “Cookieless only”/)).toBeTruthy()
  })
})

it('reads the page loads of a recording from its meta events', () => {
  expect(
    pageChanges([
      { type: 4, timestamp: 1000, data: { href: 'https://shop.example/' } },
      { type: 2, timestamp: 1001 },
      { type: 4, timestamp: 6000, data: { href: 'https://shop.example/cart?x=1' } },
    ]),
  ).toEqual([
    { at: 0, path: '/' },
    { at: 5000, path: '/cart' },
  ])
})
