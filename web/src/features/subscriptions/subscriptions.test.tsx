import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api/client'
import { headline, isEmptyReport, type SubscriptionsReport } from './subscriptions-api'
import { SubscriptionsPage } from './subscriptions-page'

const ctx = vi.hoisted(() => ({
  comparison: undefined as { from: string; to: string } | undefined,
}))
vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: { children: React.ReactNode }) => (
    <a href="/settings/tracking">{children}</a>
  ),
}))
vi.mock('@/features/report/site-toolbar', () => ({
  SiteToolbar: ({ title }: { title: string }) => <h1>{title}</h1>,
}))
vi.mock('@/features/report/site-context', () => ({
  useSite: () => ({
    site: {
      id: 1,
      name: 'Fit',
      kind: 'app',
      timezone: 'UTC',
      currency: 'EUR',
      first_event_at: '2025-01-01T00:00:00Z',
    },
    period: { from: '2026-03-01', to: '2026-03-31' },
    comparison: ctx.comparison,
    timezone: 'UTC',
    today: '2026-04-15',
    base: { site_ids: [1] },
  }),
  usePublishCompareNote: () => {},
}))

const figures = (f: Partial<SubscriptionsReport['totals']>): SubscriptionsReport['totals'] => ({
  plan: '',
  new_subscriptions: 0,
  trials: 0,
  trial_conversions: 0,
  trial_to_paid_rate: null,
  renewals: 0,
  cancellations: 0,
  churn_rate: null,
  refunds: 0,
  revenue: 0,
  active: 0,
  mrr: 0,
  ...f,
})

const report: SubscriptionsReport = {
  currency: 'EUR',
  totals: figures({
    new_subscriptions: 12,
    trials: 40,
    trial_conversions: 10,
    trial_to_paid_rate: 25,
    cancellations: 3,
    mrr: 1234.5,
    active: 90,
  }),
  plans: [
    figures({
      plan: 'pro',
      new_subscriptions: 10,
      trials: 40,
      trial_to_paid_rate: 25,
      cancellations: 2,
      active: 70,
      mrr: 1000,
      revenue: 990,
    }),
    figures({ plan: '', new_subscriptions: 2, cancellations: 1, active: 20, mrr: 234.5 }),
  ],
}

const ok = (data: unknown) =>
  Promise.resolve({ data, response: new Response(null, { status: 200 }) })

/** The coverage query: visits on the first `n` days of the comparison period (2026-01-29 …). */
const coverage = (n: number) =>
  vi.spyOn(api, 'POST').mockImplementation((() =>
    ok({
      columns: [{ id: 'date' }, { id: 'visits' }],
      rows: Array.from({ length: n }, (_, i) => [
        new Date(Date.UTC(2026, 0, 29 + i)).toISOString().slice(0, 10),
        5,
      ]),
    })) as never)

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <TooltipProvider>
        <SubscriptionsPage />
      </TooltipProvider>
    </QueryClientProvider>,
  )
}

describe('subscriptions', () => {
  beforeEach(() => {
    ctx.comparison = undefined
    vi.restoreAllMocks()
  })

  it('turns the API percentages into fractions and knows an empty report', () => {
    expect(headline(report.totals)).toEqual({
      newSubscriptions: 12,
      trialToPaid: 0.25,
      mrr: 1234.5,
      churned: 3,
    })
    expect(headline(figures({})).trialToPaid).toBeUndefined()
    expect(headline(undefined).mrr).toBeUndefined()
    expect(isEmptyReport({ ...report, plans: [] })).toBe(true)
    expect(isEmptyReport(report)).toBe(false)
    expect(isEmptyReport(undefined)).toBe(false)
  })

  it('shows no change against a previous period with an outage', async () => {
    ctx.comparison = { from: '2026-01-29', to: '2026-02-28' }
    const post = coverage(10)
    vi.spyOn(api, 'GET').mockImplementation((() => ok(report)) as never)
    renderPage()
    const strip = await screen.findByRole('group', { name: 'Subscriptions' })
    expect(await within(strip).findByText('12')).toBeInTheDocument()
    await vi.waitFor(() => expect(post).toHaveBeenCalled())
    await vi.waitFor(() => expect(within(strip).getAllByText('–').length).toBeGreaterThan(0))
    expect(within(strip).queryByText('0%')).not.toBeInTheDocument()
  })

  it('leads with the four figures and their change, then the plans', async () => {
    ctx.comparison = { from: '2026-01-29', to: '2026-02-28' }
    coverage(31)
    const get = vi.spyOn(api, 'GET').mockImplementation(((
      _: string,
      o: { params: { query: { from: string } } },
    ) =>
      ok(
        o.params.query.from === '2026-03-01'
          ? report
          : {
              ...report,
              totals: figures({
                new_subscriptions: 6,
                trials: 40,
                trial_to_paid_rate: 25,
                cancellations: 3,
                mrr: 1234.5,
              }),
            },
      )) as never)
    renderPage()
    const strip = await screen.findByRole('group', { name: 'Subscriptions' })
    expect(await within(strip).findByText('12')).toBeInTheDocument()
    expect(await within(strip).findByText('+100%')).toBeInTheDocument() // 6 → 12 new subscriptions
    expect(within(strip).getByText('25%')).toBeInTheDocument()
    expect(within(strip).getByText('€1,235')).toBeInTheDocument() // KPI amounts from 1,000 have no cents
    expect(get).toHaveBeenCalledWith('/api/v1/sites/{id}/subscriptions', {
      params: { path: { id: 1 }, query: { from: '2026-03-01', to: '2026-03-31', timezone: 'UTC' } },
    })
    const table = screen.getByRole('table', { name: /Subscriptions by plan/ })
    expect(within(table).getByText('pro')).toBeInTheDocument()
    expect(within(table).getByText('No plan')).toBeInTheDocument()
    expect(within(table).getByText('€1,000.00')).toBeInTheDocument()
  })

  it('says what to send when nothing was tracked', async () => {
    vi.spyOn(api, 'GET').mockImplementation((() =>
      ok({ ...report, totals: figures({}), plans: [] })) as never)
    renderPage()
    expect(await screen.findByText('No subscriptions in this period')).toBeInTheDocument()
    expect(screen.getByText('subscription_started')).toBeInTheDocument()
  })
})
