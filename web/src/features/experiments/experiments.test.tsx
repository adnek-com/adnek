import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api/client'
import { formatPValue } from '@/lib/format'
import type { ExperimentsResult } from './experiments-api'
import { ExperimentsPage } from './experiments-page'

const nav = vi.hoisted(() => ({ search: {} as Record<string, unknown>, setSearch: vi.fn() }))
vi.mock('@tanstack/react-router', () => ({
  useSearch: () => nav.search,
  Link: ({ children }: { children: React.ReactNode }) => <a href="/settings/goals">{children}</a>,
}))
vi.mock('@/features/report/site-toolbar', () => ({
  SiteToolbar: ({ title }: { title: string }) => <h1>{title}</h1>,
}))
vi.mock('@/features/report/site-context', () => ({
  useSite: () => ({
    site: { id: 1, name: 'Fit', kind: 'website', timezone: 'UTC' },
    base: { site_ids: [1], timezone: 'UTC' },
    period: { from: '2026-11-01', to: '2026-11-30' },
    setSearch: nav.setSearch,
  }),
}))

const result: ExperimentsResult = {
  goal_id: 7,
  min_visits: 100,
  min_conversions: 5,
  alpha: 0.05,
  experiments: [
    {
      name: 'checkout',
      property: 'exp_checkout',
      visits: 2040,
      variants: [
        {
          variant: 'control',
          control: true,
          visits: 1000,
          visitors: 900,
          conversions: 100,
          conversion_rate: 0.1,
          status: 'control',
        },
        {
          variant: 'b',
          visits: 1000,
          visitors: 910,
          conversions: 130,
          conversion_rate: 0.13,
          uplift: 0.3,
          p_value: 0.0355,
          status: 'significant',
        },
        {
          variant: 'c',
          visits: 40,
          visitors: 40,
          conversions: 2,
          conversion_rate: 0.05,
          uplift: -0.5,
          status: 'insufficient_data',
        },
      ],
    },
  ],
}

const ok = (data: unknown) =>
  Promise.resolve({ data, response: new Response(null, { status: 200 }) })
const goals = (list: unknown[]) =>
  vi.spyOn(api, 'GET').mockImplementation((() => ok({ goals: list })) as never)

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <TooltipProvider>
        <ExperimentsPage />
      </TooltipProvider>
    </QueryClientProvider>,
  )
}

describe('experiments (P-11)', () => {
  beforeEach(() => {
    nav.search = {}
    vi.restoreAllMocks()
  })

  it('shows each variant with its rate, uplift and an honest result', async () => {
    goals([
      { id: 3, name: 'Archived', archived: true },
      { id: 7, name: 'Signup', archived: false },
      { id: 8, name: 'Trial', archived: false },
    ])
    const post = vi.spyOn(api, 'POST').mockImplementation((() => ok(result)) as never)
    renderPage()
    expect(await screen.findByText('checkout')).toBeInTheDocument()
    // The first active goal is the default.
    expect(post).toHaveBeenCalledWith('/api/v1/sites/{id}/experiments', {
      params: { path: { id: 1 } },
      body: { from: '2026-11-01', to: '2026-11-30', timezone: 'UTC', goal_id: 7 },
    })
    const rows = screen.getAllByRole('row')
    const b = rows.find((r) => within(r).queryByText('b')) as HTMLElement
    expect(within(b).getByText('13%')).toBeInTheDocument()
    expect(within(b).getByText('+30%')).toBeInTheDocument()
    expect(within(b).getByText('Significant')).toBeInTheDocument()
    const c = rows.find((r) => within(r).queryByText('c')) as HTMLElement
    expect(within(c).getByText('Too little data')).toBeInTheDocument()
    expect(screen.getByText('(control)')).toBeInTheDocument()
    expect(screen.getByText(/once both have 100 visits and 5 conversions/)).toBeInTheDocument()
  })

  it('says what to send when no experiment ran, and asks for a goal first', async () => {
    goals([{ id: 7, name: 'Signup', archived: false }])
    vi.spyOn(api, 'POST').mockImplementation((() => ok({ ...result, experiments: [] })) as never)
    const { unmount } = renderPage()
    expect(await screen.findByText('No experiments in this period')).toBeInTheDocument()
    unmount()
    vi.restoreAllMocks()
    goals([])
    const post = vi.spyOn(api, 'POST')
    renderPage()
    expect(await screen.findByText('No goals yet')).toBeInTheDocument()
    expect(post).not.toHaveBeenCalled()
  })

  it('formats p-values', () => {
    expect(formatPValue(0.0355, 'en-US')).toBe('0.036')
    expect(formatPValue(0.0004, 'en-US')).toBe('< 0.001')
    expect(formatPValue(undefined)).toBe('–')
  })
})
