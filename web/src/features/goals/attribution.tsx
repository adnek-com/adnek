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
/** time_decay: after how many days a visit's share halves. */
export type HalfLife = 1 | 3 | 7 | 14 | 30
type Dimension = NonNullable<AttributionQuery['dimension']>

/** The default where attribution applies (docs: tracking › Attribution across visits). */
export const DEFAULT_MODEL: AttributionModel = 'last_non_direct'
export const DEFAULT_HALF_LIFE: HalfLife = 7
export const HALF_LIVES: HalfLife[] = [1, 3, 7, 14, 30]

export const MODELS: { value: AttributionModel; label: string }[] = [
  { value: 'last_non_direct', label: t('Last non-direct') },
  { value: 'first_touch', label: t('First touch') },
  { value: 'linear', label: t('Linear') },
  { value: 'position_based', label: t('Position-based') },
  { value: 'time_decay', label: t('Time decay') },
  { value: 'last_touch', label: t('Last touch') },
  { value: 'visit', label: t('Converting visit') },
]

const LOOKBACKS: { value: '30' | '90'; label: string }[] = [
  { value: '30', label: t('{count} days', { count: 30 }) },
  { value: '90', label: t('{count} days', { count: 90 }) },
]

/** Fractional models split one conversion, so their figures keep 2 decimals. */
export const fractional = (m: AttributionModel) =>
  m === 'linear' || m === 'position_based' || m === 'time_decay'

/** The model, lookback and (time decay) half-life of the breakdowns. */
export interface AttributionSettings {
  model: AttributionModel
  lookback: Lookback
  halfLife: HalfLife
}

/** Models that credit only the converting visit need no lookback. */
export const acrossVisits = (m: AttributionModel) => m !== 'visit' && m !== 'last_touch'

/** The goal's conversions credited by `model` to the values of `dimension` (POST …/attribution). */
export function useAttribution(
  goalId: number,
  dimension: Dimension,
  { model, lookback, halfLife }: AttributionSettings,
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
    ...(model === 'time_decay' ? { half_life_days: halfLife } : {}),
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
 * The model, lookback and half-life above a goal's breakdowns, and one muted line on what they credit. Off
 * (disabled, with the reason) while filters are set: attribution reads every visit of a person, filters select
 * single visits.
 */
export function AttributionBar({
  settings,
  onChange,
  identified,
  conversions,
  filtered,
}: {
  settings: AttributionSettings
  onChange: (settings: AttributionSettings) => void
  identified?: number
  conversions?: number
  filtered: boolean
}) {
  const { model, lookback, halfLife } = settings
  const across = !filtered && acrossVisits(model)
  const set = (patch: Partial<AttributionSettings>) => onChange({ ...settings, ...patch })
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
      <span className="text-headline text-fg">{t('Attribution')}</span>
      <Select
        aria-label={t('Attribution model')}
        className="w-auto min-w-44"
        value={filtered ? 'visit' : model}
        disabled={filtered}
        onValueChange={(v) => set({ model: v as AttributionModel })}
        options={MODELS}
      />
      {across && model === 'time_decay' && (
        <Select
          aria-label={t('Half-life')}
          className="w-auto min-w-28"
          value={String(halfLife)}
          onValueChange={(v) => set({ halfLife: Number(v) as HalfLife })}
          options={HALF_LIVES.map((d) => ({
            value: String(d),
            label: t('Half-life {period}', { period: t('{count} days', { count: d }) }),
          }))}
        />
      )}
      {across && (
        <SegmentedControl<'30' | '90'>
          label={t('Lookback window')}
          value={String(lookback) as '30' | '90'}
          onValueChange={(v) => set({ lookback: Number(v) as Lookback })}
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
              (model === 'time_decay'
                ? ` ${t(
                    'A visit’s share halves with every {period} it lies before the conversion.',
                    {
                      period: t('{count} days', { count: halfLife }),
                    },
                  )}`
                : '') +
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
  settings,
  title,
  currency,
  hasValue,
}: {
  goalId: number
  dimension: Dimension
  settings: AttributionSettings
  title: string
  currency: string
  hasValue: boolean
}) {
  const q = useAttribution(goalId, dimension, settings)
  const rows: Row[] = (q.data?.rows ?? []).map((r) => ({
    [dimension]: r.value,
    conversions: r.conversions,
    revenue: r.revenue,
  }))
  const count = (v: number) => (fractional(settings.model) ? formatRatio(v) : formatCount(v))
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
            className: '@max-7xl/table:hidden',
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
