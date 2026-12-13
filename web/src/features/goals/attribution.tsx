import { useQuery } from '@tanstack/react-query'
import { Card, CardHeader, CardTitle } from '@/components/ui/card'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { useSite } from '@/features/report/site-context'
import { api, unwrap } from '@/lib/api/client'
import type { components } from '@/lib/api/schema.gen'
import { dimensionName } from '@/lib/areas'
import { formatCount, formatMoney, formatRatio } from '@/lib/format'
import { lower, t } from '@/lib/i18n'
import { dimensionColumns, NoDataEmpty } from '../report/breakdown'

type AttributionQuery = components['schemas']['AttributionQuery']
export type AttributionModel = NonNullable<AttributionQuery['model']>
export type Lookback = NonNullable<AttributionQuery['lookback_days']>
type Dimension = NonNullable<AttributionQuery['dimension']>

/** The default where attribution applies (docs: tracking › Attribution across visits). */
export const DEFAULT_MODEL: AttributionModel = 'last_non_direct'

export const MODELS: { value: AttributionModel; label: string }[] = [
  { value: 'last_non_direct', label: t('Last non-direct') },
  { value: 'first_touch', label: t('First touch') },
  { value: 'linear', label: t('Linear') },
  { value: 'position_based', label: t('Position-based') },
  { value: 'visit', label: t('Converting visit') },
]

const LOOKBACKS: { value: '30' | '90'; label: string }[] = [
  { value: '30', label: t('{count} days', { count: 30 }) },
  { value: '90', label: t('{count} days', { count: 90 }) },
]

/** Fractional models split one conversion, so their figures keep 2 decimals. */
export const fractional = (m: AttributionModel) => m === 'linear' || m === 'position_based'

/** The goal's conversions credited by `model` to the values of `dimension` (POST …/attribution). */
export function useAttribution(
  goalId: number,
  dimension: Dimension,
  model: AttributionModel,
  lookback: Lookback,
  enabled = true,
) {
  const { site, period, base } = useSite()
  const body: AttributionQuery = {
    from: period.from,
    to: period.to,
    timezone: base.timezone,
    conversion: `goal:${goalId}`,
    dimension,
    model,
    lookback_days: lookback,
    limit: 10,
  }
  return useQuery({
    queryKey: ['attribution', site.id, body],
    queryFn: () =>
      unwrap(
        api.POST('/api/v1/sites/{id}/attribution', { params: { path: { id: site.id } }, body }),
      ),
    enabled,
    staleTime: 60_000,
  })
}

/**
 * The model and lookback above a goal's breakdowns, and one muted line on what they credit. Off (disabled, with
 * the reason) while filters are set: attribution reads every visit of a person, filters select single visits.
 */
export function AttributionBar({
  model,
  lookback,
  onChange,
  identified,
  conversions,
  filtered,
}: {
  model: AttributionModel
  lookback: Lookback
  onChange: (model: AttributionModel, lookback: Lookback) => void
  identified?: number
  conversions?: number
  filtered: boolean
}) {
  const across = !filtered && model !== 'visit'
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
      <span className="text-headline text-fg">{t('Attribution')}</span>
      <Select
        aria-label={t('Attribution model')}
        className="w-auto min-w-44"
        value={filtered ? 'visit' : model}
        disabled={filtered}
        onValueChange={(v) => onChange(v as AttributionModel, lookback)}
        options={MODELS}
      />
      {across && (
        <SegmentedControl<'30' | '90'>
          label={t('Lookback window')}
          value={String(lookback) as '30' | '90'}
          onValueChange={(v) => onChange(model, Number(v) as Lookback)}
          options={LOOKBACKS}
        />
      )}
      <p className="basis-full text-callout text-fg-muted">
        {filtered
          ? t('Filters select single visits, so conversions count for the converting visit.')
          : across
            ? t(
                'Credits the visits of people with consent or a user ID up to {days} days before. Cookieless visitor IDs change daily, so those conversions count for the converting visit.',
                { days: lookback },
              ) +
              (conversions
                ? ` ${t('{identified} of {conversions} conversions were credited across visits.', {
                    identified: formatCount(identified ?? 0),
                    conversions: formatCount(conversions),
                  })}`
                : '')
            : t('Each conversion counts for the visit it happened in.')}
      </p>
    </div>
  )
}

type Row = Record<string, unknown> & { conversions: number; revenue: number }

/** Top 10 values of `dimension` by the goal's credited conversions (and revenue when the goal has a value). */
export function AttributedBreakdown({
  goalId,
  dimension,
  model,
  lookback,
  title,
  currency,
  hasValue,
}: {
  goalId: number
  dimension: Dimension
  model: AttributionModel
  lookback: Lookback
  title: string
  currency: string
  hasValue: boolean
}) {
  const q = useAttribution(goalId, dimension, model, lookback)
  const rows: Row[] = (q.data?.rows ?? []).map((r) => ({
    [dimension]: r.value,
    conversions: r.conversions,
    revenue: r.revenue,
  }))
  const count = (v: number) => (fractional(model) ? formatRatio(v) : formatCount(v))
  const columns: DataTableColumn<Row>[] = [
    ...(dimensionColumns(dimension, []) as DataTableColumn<Row>[]),
    {
      id: 'conversions',
      header: t('Conversions'),
      kind: 'metric',
      value: (r) => r.conversions,
      render: (r) => count(r.conversions),
    },
    ...(hasValue
      ? [
          {
            id: 'revenue',
            header: t('Revenue'),
            kind: 'metric' as const,
            value: (r: Row) => r.revenue,
            render: (r: Row) => formatMoney(r.revenue, currency),
            className: 'max-xl:hidden',
          },
        ]
      : []),
  ]
  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
      </CardHeader>
      <div className="pt-3">
        <DataTable
          caption={t('Credited conversions by {dimensionName}', {
            dimensionName: lower(dimensionName(dimension)),
          })}
          rows={rows}
          rowId={(r) => String(r[dimension] ?? '')}
          columns={columns}
          loading={q.isPending}
          error={q.isError ? q.error.message : undefined}
          onRetry={() => q.refetch()}
          empty={<NoDataEmpty />}
        />
      </div>
    </Card>
  )
}
