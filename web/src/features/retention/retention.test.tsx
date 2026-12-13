import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api/client'
import { parseCondition, type RetentionResult, serializeCondition, shade } from './retention-api'
import { CohortTable, RetentionPage } from './retention-page'

const nav = vi.hoisted(() => ({ search: {} as Record<string, unknown>, setSearch: vi.fn() }))
vi.mock('@tanstack/react-router', () => ({ useSearch: () => nav.search }))
vi.mock('@/features/report/site-toolbar', () => ({
  SiteToolbar: ({ title }: { title: string }) => <h1>{title}</h1>,
}))
vi.mock('@/features/report/site-context', () => ({
  useSite: () => ({
    site: { id: 1, name: 'Fit', kind: 'website', timezone: 'UTC' },
    base: { site_ids: [1], timezone: 'UTC' },
    period: { from: '2026-10-05', to: '2026-10-18' },
    setSearch: nav.setSearch,
  }),
}))

const result: RetentionResult = {
  granularity: 'week',
  by: 'visitor',
  from: '2026-10-05',
  to: '2026-10-18',
  periods: 3,
  people: 5,
  average: [
    { period: 1, returned: 2, rate: 0.4 },
    { period: 2, returned: 2, rate: 0.6667 },
  ],
  cohorts: [
    {
      period: '2026-10-05',
      size: 3,
      cells: [
        { period: 1, returned: 1, rate: 0.3333 },
        { period: 2, returned: 2, rate: 0.6667 },
        { period: 3, returned: 1, rate: 0.3333, running: true },
      ],
    },
    { period: '2026-10-12', size: 2, cells: [{ period: 1, returned: 1, rate: 0.5 }] },
  ],
}

const ok = (data: unknown) =>
  Promise.resolve({ data, response: new Response(null, { status: 200 }) })

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <TooltipProvider>
        <RetentionPage />
      </TooltipProvider>
    </QueryClientProvider>,
  )
}

describe('retention', () => {
  beforeEach(() => {
    nav.search = {}
    nav.setSearch.mockReset()
    vi.restoreAllMocks()
  })

  it('reads conditions from the URL and writes them back', () => {
    expect(parseCondition(undefined, 'first_visit')).toEqual({ type: 'first_visit' })
    expect(parseCondition('goal_id:5', 'first_visit')).toEqual({ type: 'goal_id', value: '5' })
    expect(parseCondition('event_name:a:b', 'any_visit')).toEqual({
      type: 'event_name',
      value: 'a:b',
    })
    expect(parseCondition('goal_id:x', 'any_visit')).toEqual({ type: 'any_visit' })
    expect(serializeCondition({ type: 'any_visit' })).toBeUndefined()
    expect(serializeCondition({ type: 'event_name', value: 'workout' })).toBe('event_name:workout')
    expect(shade(0, 1)).toBe(0)
    expect(shade(0.5, 0.5)).toBe(45)
    expect(shade(0.25, 0.5)).toBeLessThan(45)
  })

  it('shows cohorts as rows with rate and count per period', () => {
    render(<CohortTable result={result} />)
    const rows = screen.getAllByRole('row')
    expect(within(rows[0] as HTMLElement).getByText('Week 3')).toBeInTheDocument()
    expect(within(rows[1] as HTMLElement).getByText('All cohorts')).toBeInTheDocument()
    const first = rows[2] as HTMLElement
    expect(within(first).getByText('67%')).toBeInTheDocument()
    expect(within(first).getByTitle('1 of 3 came back (33%)')).toBeInTheDocument()
    expect(within(first).getByTitle('1 of 3 came back (33%) (so far)')).toHaveClass('italic')
    // The second cohort's weeks 2 and 3 have not started: a dash with a reason, never 0.
    expect(within(rows[3] as HTMLElement).getAllByText('Not started yet')).toHaveLength(2)
  })

  it('sends the definition and explains an empty table without consent', async () => {
    nav.search = { by: undefined, g: 'month', entry: 'event_name:workout' }
    vi.spyOn(api, 'GET').mockImplementation((() => ok({ goals: [] })) as never)
    const post = vi
      .spyOn(api, 'POST')
      .mockImplementation((() =>
        ok({ ...result, people: 0, cohorts: [], average: [], cookieless_visitors: 12 })) as never)
    renderPage()
    expect(
      await screen.findByText(/12 visitors came without consent\. Their visitor id changes/),
    ).toBeInTheDocument()
    expect(post).toHaveBeenCalledWith('/api/v1/sites/{id}/retention', {
      params: { path: { id: 1 } },
      body: expect.objectContaining({
        granularity: 'month',
        by: 'visitor',
        entry: { type: 'event_name', value: 'workout' },
        return: { type: 'any_visit' },
      }),
    })
  })
})
