import { useQuery } from '@tanstack/react-query'
import { useMemo } from 'react'
import { t } from '@/lib/i18n'
import { api, type CatalogMetric, unwrap, useCatalog } from './api/client'
import type { paths } from './api/schema.gen'
import { METRICS } from './areas'
import { type GoodDirection, goodDirectionOf } from './compare'
import type { MetricUnit } from './format'

export interface MetricInfo {
  id: string
  label: string
  unit: MetricUnit
  description?: string
  details?: string
  good: GoodDirection
}

export type CalculatedMetric = NonNullable<
  paths['/api/v1/orgs/{id}/calculated-metrics']['get']['responses']['200']['content']['application/json']['metrics']
>[number]

/** The calculated metrics of an org (query ids calc:<id>). */
export function useCalculatedMetrics(orgId: number | undefined) {
  return useQuery({
    queryKey: ['calc-metrics', orgId],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/orgs/{id}/calculated-metrics', {
          params: { path: { id: orgId as number } },
        }),
      ),
    enabled: orgId !== undefined,
    select: (d) => d.metrics ?? [],
    staleTime: 60_000,
  })
}

/** sum:props.<key> / avg:props.<key>: the aggregate and key, else undefined. */
export const propMetric = (id: string) => {
  const m = /^(sum|avg):props\.([A-Za-z0-9_.-]{1,64})$/.exec(id)
  return m ? { agg: m[1] as 'sum' | 'avg', key: m[2] as string } : undefined
}

/** The metric fields the UI reads from a catalog entry. */
export type MetricEntry = Pick<CatalogMetric, 'id' | 'name' | 'unit' | 'good_direction'> &
  Partial<Pick<CatalogMetric, 'description' | 'details'>>

/** Name, unit, definitions and good direction of one metric id (static labels as fallback). */
export function metricInfo(
  id: string,
  metrics: readonly MetricEntry[],
  calcs?: readonly CalculatedMetric[],
): MetricInfo {
  const prop = propMetric(id)
  if (prop)
    return {
      id,
      label:
        prop.agg === 'sum'
          ? t('Sum of {key}', { key: prop.key })
          : t('Average of {key}', { key: prop.key }),
      unit: 'ratio',
      good: 'neutral',
    }
  if (id.startsWith('calc:') && calcs) {
    const c = calcs.find((x) => x.metric === id)
    return {
      id,
      label: c?.name ?? id,
      unit: c?.format === 'percent' ? 'percent' : c?.format === 'currency' ? 'currency' : 'ratio',
      good: 'neutral',
    }
  }
  // Per-goal ids (goal:<id>:<kind>) are not in the catalog; the page names the goal.
  const goal = id.match(/^goal:\d+:(conversions|conversion_rate|revenue)$/)?.[1]
  if (goal) {
    const base = metrics.find((x) => x.id === goal)
    return {
      id,
      label: base?.name ?? (goal === 'revenue' ? t('Revenue') : (METRICS[goal]?.label ?? goal)),
      unit: goal === 'conversion_rate' ? 'percent' : 'count',
      description: base?.description,
      details: base?.details,
      good: 'up',
    }
  }
  const m = metrics.find((x) => x.id === id)
  return {
    id,
    label: m?.name ?? METRICS[id]?.label ?? id,
    unit: m?.unit ?? METRICS[id]?.unit ?? 'count',
    description: m?.description,
    details: m?.details,
    good: goodDirectionOf(id, m?.good_direction),
  }
}

/**
 * `metricInfo` over the catalog. With `orgId` the org's calculated metrics (calc:<id>) resolve too.
 * One object per id until the catalog changes, so memos keyed on it hold (charts redraw only then).
 */
export function useMetricInfo(orgId?: number): (id: string) => MetricInfo {
  const catalog = useCatalog()
  const calcs = useCalculatedMetrics(orgId).data
  return useMemo(() => {
    const cache = new Map<string, MetricInfo>()
    return (id: string) => {
      let info = cache.get(id)
      if (!info) {
        info = metricInfo(id, catalog.data?.metrics ?? [], calcs ?? [])
        cache.set(id, info)
      }
      return info
    }
  }, [catalog.data, calcs])
}

/**
 * The API returns percent metrics as 0–100; the UI formats fractions (0–1). A null value is "not measured"
 * (avg. time on page without reports, a Web Vital nobody sent) and stays undefined, so it renders "–", never 0.
 */
export const toFraction = (unit: MetricUnit, v: unknown): number | undefined =>
  v === undefined || v === null || v === ''
    ? undefined
    : unit === 'percent'
      ? Number(v) / 100
      : Number(v)
