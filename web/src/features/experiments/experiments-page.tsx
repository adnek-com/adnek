import { Link, useSearch } from '@tanstack/react-router'
import { ChevronRight } from 'lucide-react'
import { useId } from 'react'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Stack } from '@/components/ui/card-grid'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { Label } from '@/components/ui/input'
import { Select } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { useGoals } from '@/features/goals/goals-api'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { ApiError } from '@/lib/api/client'
import {
  formatCount,
  formatDayRange,
  formatPercent,
  formatPValue,
  formatRelativeDelta,
  MISSING,
} from '@/lib/format'
import { t, tr } from '@/lib/i18n'
import { type Experiment, type ExperimentVariant, useExperiments } from './experiments-api'

export interface ExperimentsSearch {
  goal?: number
}

const link =
  'hit-area inline-flex items-center gap-1 rounded-sm text-body font-medium text-fg hover:underline'

/**
 * Conversions › Experiments: per experiment (the property exp_<name>, its value the variant) the
 * conversion rate of one goal per variant, the uplift against the control and whether the
 * difference is significant. The goal is URL state (`goal`); default the first active goal.
 */
export function ExperimentsPage() {
  const { site, base, period, setSearch } = useSite()
  const s = useSearch({ strict: false }) as ExperimentsSearch
  const id = useId()
  const goals = useGoals(site.id)
  const active = (goals.data ?? []).filter((g) => !g.archived)
  const goalId = active.find((g) => g.id === s.goal)?.id ?? active[0]?.id
  const q = useExperiments(
    site.id,
    goalId === undefined
      ? undefined
      : {
          from: period.from,
          to: period.to,
          timezone: base.timezone,
          goal_id: goalId,
          ...(base.filters?.length ? { filters: base.filters } : {}),
        },
  )

  let body: React.ReactNode
  if (goals.isPending || (goalId !== undefined && q.isPending)) {
    body = (
      <Card>
        <Skeleton className="m-(--card-p) h-40" />
      </Card>
    )
  } else if (goalId === undefined) {
    body = (
      <Card>
        <EmptyState
          title={t('No goals yet')}
          link={
            <Link to="/settings/$pane" params={{ pane: 'goals' }} className={link}>
              {t('Goals')}
              <ChevronRight aria-hidden="true" className="size-3.5" />
            </Link>
          }
        >
          {t('An experiment compares the conversion rate of a goal. Create a goal first.')}
        </EmptyState>
      </Card>
    )
  } else if (q.isError) {
    body = (
      <Card>
        <EmptyState
          error
          title={t("Experiments couldn't load.")}
          onRetry={() => q.refetch()}
          details={q.error instanceof Error ? q.error.message : undefined}
        >
          {q.error instanceof ApiError && q.error.status === 429
            ? t('Too many queries right now; try again in a few seconds.')
            : undefined}
        </EmptyState>
      </Card>
    )
  } else if (!q.data?.experiments.length) {
    body = (
      <Card>
        <EmptyState title={t('No experiments in this period')}>
          {tr('Send the variant each visitor sees as the property {prop}, e.g. {code}.', {
            prop: <code className="font-mono">exp_&lt;name&gt;</code>,
            code: (
              <code className="font-mono">
                adnek('pageview', {'{'} props: {'{'} exp_checkout: 'b' {'}'} {'}'})
              </code>
            ),
          })}
        </EmptyState>
      </Card>
    )
  } else {
    const { min_visits, min_conversions } = q.data
    body = q.data.experiments.map((x) => (
      <ExperimentCard
        key={x.property}
        experiment={x}
        range={formatDayRange(period.from, period.to)}
        footnote={t(
          'Significant: a two-sided z-test at the 95 % level, per variant against the control, once both have {visits} visits and {conversions} conversions. Fix the sample size before you start; checking daily and stopping at the first significant result overstates it.',
          { visits: formatCount(min_visits), conversions: formatCount(min_conversions) },
        )}
      />
    ))
  }

  return (
    <>
      <SiteToolbar title={t('Experiments')} compare={false} />
      <div className="mb-4 flex flex-wrap items-end justify-between gap-x-6 gap-y-3">
        <p className="max-w-prose text-caption text-fg-muted">
          {t(
            'Compares the conversion rate of a goal per variant. A visit counts for the first variant it saw; adnek doesn’t assign variants.',
          )}
        </p>
        {active.length > 0 && (
          <div className="flex w-64 flex-col gap-1.5">
            <Label htmlFor={id}>{t('Goal')}</Label>
            <Select
              id={id}
              value={String(goalId)}
              onValueChange={(v) =>
                setSearch({ goal: Number(v) === active[0]?.id ? undefined : Number(v) } as never)
              }
              options={active.map((g) => ({ value: String(g.id), label: g.name }))}
            />
          </div>
        )}
      </div>
      <Stack>{body}</Stack>
    </>
  )
}

/** One experiment: its variants, the control first. */
export function ExperimentCard({
  experiment,
  range,
  footnote,
}: {
  experiment: Experiment
  range: string
  footnote: string
}) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>{experiment.name}</CardTitle>
      </CardHeader>
      <CardContent className="px-0 pb-0">
        <DataTable
          caption={t('Variants of {name}, {range}', { name: experiment.name, range })}
          rows={experiment.variants}
          rowId={(r) => r.variant}
          columns={COLUMNS()}
          footnote={footnote}
        />
      </CardContent>
    </Card>
  )
}

/** The control's cells without a comparison: a dash with its reason. */
const baseline = () => (
  <>
    <span aria-hidden="true">{MISSING}</span>
    <span className="sr-only">{t('Control')}</span>
  </>
)

export function significanceText(v: ExperimentVariant): string {
  switch (v.status) {
    case 'significant':
      return t('Significant')
    case 'not_significant':
      return t('Not significant yet')
    case 'insufficient_data':
      return t('Too little data')
    default:
      return t('Control')
  }
}

const COLUMNS = (): DataTableColumn<ExperimentVariant>[] => [
  {
    id: 'variant',
    header: t('Variant'),
    kind: 'dimension',
    value: (r) => r.variant,
    render: (r) =>
      r.control ? (
        <span>
          {r.variant} <span className="text-fg-muted">{t('(control)')}</span>
        </span>
      ) : (
        r.variant
      ),
  },
  {
    id: 'visits',
    header: t('Visits'),
    kind: 'metric',
    value: (r) => r.visits,
    render: (r) => formatCount(r.visits),
  },
  {
    id: 'visitors',
    header: t('Visitors'),
    kind: 'metric',
    value: (r) => r.visitors,
    render: (r) => formatCount(r.visitors),
    className: 'max-md:hidden',
  },
  {
    id: 'conversions',
    header: t('Conversions'),
    kind: 'metric',
    value: (r) => r.conversions,
    render: (r) => formatCount(r.conversions),
    className: 'max-md:hidden',
  },
  {
    id: 'conversion_rate',
    header: t('Conversion rate'),
    kind: 'metric',
    value: (r) => r.conversion_rate,
    render: (r) => formatPercent(r.conversion_rate),
    emphasis: true,
  },
  {
    id: 'uplift',
    header: t('Uplift'),
    kind: 'metric',
    value: (r) => r.uplift ?? 0,
    render: (r) =>
      r.control ? baseline() : r.uplift == null ? MISSING : formatRelativeDelta(r.uplift),
  },
  {
    id: 'p_value',
    header: t('p-value'),
    kind: 'metric',
    value: (r) => r.p_value ?? 1,
    render: (r) => (r.control ? baseline() : formatPValue(r.p_value)),
    className: 'max-md:hidden',
  },
  {
    id: 'status',
    header: t('Result'),
    kind: 'metric',
    value: (r) => r.status,
    render: (r) =>
      r.control ? (
        baseline()
      ) : (
        <span className={r.status === 'significant' ? 'font-medium text-fg' : 'text-fg-muted'}>
          {significanceText(r)}
        </span>
      ),
  },
]
