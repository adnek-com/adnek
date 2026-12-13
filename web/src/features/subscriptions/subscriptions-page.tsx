import { Link } from '@tanstack/react-router'
import { ChevronRight } from 'lucide-react'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Stack } from '@/components/ui/card-grid'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { KpiItem, KpiStrip } from '@/components/ui/kpi-strip'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { type Comparability, computeDelta, includesToday } from '@/lib/compare'
import { ymd } from '@/lib/dates'
import { formatCount, formatDayRange, formatMoney, formatPercent, MISSING } from '@/lib/format'
import { t, tr } from '@/lib/i18n'
import {
  headline,
  isEmptyReport,
  type SubscriptionFigures,
  useSubscriptions,
} from './subscriptions-api'

const link =
  'hit-area inline-flex items-center gap-1 rounded-sm text-body font-medium text-fg hover:underline'

/** Subscriptions: four headline figures with their change, then the same figures per plan. */
export function SubscriptionsPage() {
  const { site, period, comparison, timezone, today } = useSite()
  const now = useSubscriptions(site.id, period, timezone)
  const before = useSubscriptions(site.id, comparison, timezone)
  const cur = headline(now.data?.totals)
  const prev = headline(before.data?.totals)
  const currency = now.data?.currency ?? site.currency
  const money = (v: number | undefined, context: 'kpi' | 'table' = 'table') =>
    formatMoney(v, currency, context)
  const comparisonLabel = comparison ? formatDayRange(comparison.from, comparison.to) : ''
  const comparability: Comparability | undefined = comparison && {
    previousFrom: comparison.from,
    previousTo: comparison.to,
    firstEventDay: site.first_event_at ? ymd(new Date(site.first_event_at), timezone) : undefined,
  }
  const delta = (
    current: number | undefined,
    previous: number | undefined,
    unit: 'count' | 'percent' | 'currency',
    good: 'up' | 'down' = 'up',
  ) =>
    comparability && before.isSuccess
      ? computeDelta({
          current,
          previous,
          unit,
          goodDirection: good,
          comparability,
          inProgress: includesToday(period.to, today),
        })
      : undefined
  const loading = now.isPending || (Boolean(comparison) && before.isPending)

  return (
    <>
      <SiteToolbar title={t('Subscriptions')} />
      <Stack>
        {now.isError ? (
          <Card>
            <EmptyState
              error
              title={t("The subscription figures couldn't load.")}
              onRetry={() => now.refetch()}
              details={now.error.message}
            />
          </Card>
        ) : (
          <KpiStrip pressable={false} label={t('Subscriptions')}>
            <KpiItem
              label={t('New subscriptions')}
              value={formatCount(cur.newSubscriptions, 'kpi')}
              delta={delta(cur.newSubscriptions, prev.newSubscriptions, 'count')}
              comparisonLabel={comparisonLabel}
              previousText={formatCount(prev.newSubscriptions)}
              description={t(
                'Paid starts in the period: subscriptions without a trial plus converted trials.',
              )}
              loading={loading}
            />
            <KpiItem
              label={t('Trial to paid')}
              value={formatPercent(cur.trialToPaid)}
              delta={delta(cur.trialToPaid, prev.trialToPaid, 'percent')}
              comparisonLabel={comparisonLabel}
              previousText={formatPercent(prev.trialToPaid)}
              description={t('Trials converted in the period per trial started in it.')}
              details={t(
                'A period figure, not a cohort: a trial started late in the period may convert in the next one.',
              )}
              loading={loading}
            />
            <KpiItem
              label={t('MRR')}
              value={money(cur.mrr, 'kpi')}
              exactValue={money(cur.mrr)}
              delta={delta(cur.mrr, prev.mrr, 'currency')}
              comparisonLabel={comparisonLabel}
              previousText={money(prev.mrr)}
              description={t('Monthly recurring revenue at the end of the period, an estimate.')}
              details={t(
                'Every payment counts until its interval ends, converted to one month (a yearly plan counts a twelfth); refunded payments are subtracted.',
              )}
              loading={loading}
            />
            <KpiItem
              label={t('Churned')}
              value={formatCount(cur.churned, 'kpi')}
              delta={delta(cur.churned, prev.churned, 'count', 'down')}
              comparisonLabel={comparisonLabel}
              previousText={formatCount(prev.churned)}
              description={t('Subscriptions cancelled in the period.')}
              loading={loading}
            />
          </KpiStrip>
        )}
        <Card>
          <CardHeader>
            <CardTitle>{t('By plan')}</CardTitle>
          </CardHeader>
          <CardContent className="px-0 pb-0">
            {isEmptyReport(now.data) ? (
              <SetupEmpty />
            ) : (
              <DataTable
                caption={t('Subscriptions by plan, {range}', {
                  range: formatDayRange(period.from, period.to),
                })}
                rows={now.data?.plans ?? []}
                rowId={(r) => r.plan}
                loading={now.isPending}
                error={now.isError ? now.error.message : undefined}
                onRetry={() => now.refetch()}
                columns={planColumns(money)}
                footnote={t(
                  'MRR and active subscriptions are read at the end of the period; the other figures count the period. Amounts in {currency}.',
                  { currency },
                )}
              />
            )}
          </CardContent>
        </Card>
      </Stack>
    </>
  )
}

/** Plan, then the figures; on phones only the plan, new subscriptions and MRR stay. */
function planColumns(
  money: (v: number | undefined) => string,
): DataTableColumn<SubscriptionFigures>[] {
  const count = (
    id: keyof SubscriptionFigures,
    header: string,
    hide = true,
  ): DataTableColumn<SubscriptionFigures> => ({
    id,
    header,
    kind: 'metric',
    value: (r) => Number(r[id] ?? 0),
    render: (r) => formatCount(Number(r[id] ?? 0)),
    className: hide ? 'max-md:hidden' : undefined,
  })
  const rate = (r: number | null) => (r == null ? MISSING : formatPercent(r / 100))
  return [
    {
      id: 'plan',
      header: t('Plan'),
      kind: 'dimension',
      value: (r) => r.plan,
      render: (r) => r.plan || t('No plan'),
      muted: (r) => !r.plan,
    },
    { ...count('new_subscriptions', t('New'), false), emphasis: true },
    count('trials', t('Trials')),
    {
      id: 'trial_to_paid_rate',
      header: t('Trial to paid'),
      kind: 'metric',
      value: (r) => r.trial_to_paid_rate ?? -1,
      render: (r) => rate(r.trial_to_paid_rate),
      className: 'max-md:hidden',
    },
    count('cancellations', t('Churned')),
    count('active', t('Active')),
    {
      id: 'revenue',
      header: t('Revenue'),
      kind: 'metric',
      value: (r) => r.revenue,
      render: (r) => money(r.revenue),
      className: 'max-md:hidden',
    },
    {
      id: 'mrr',
      header: t('MRR'),
      kind: 'metric',
      value: (r) => r.mrr,
      render: (r) => money(r.mrr),
    },
  ]
}

/** No subscription event in the period: say what to send. */
function SetupEmpty() {
  return (
    <EmptyState
      title={t('No subscriptions in this period')}
      link={
        <Link to="/settings/$pane" params={{ pane: 'tracking' }} className={link}>
          {t('Tracking code')}
          <ChevronRight aria-hidden="true" className="size-3.5" />
        </Link>
      }
    >
      {tr(
        'Send {started}, {renewed} and {cancelled} events with the props plan, interval and amount.',
        {
          started: <code className="font-mono">subscription_started</code>,
          renewed: <code className="font-mono">subscription_renewed</code>,
          cancelled: <code className="font-mono">subscription_cancelled</code>,
        },
      )}
    </EmptyState>
  )
}
