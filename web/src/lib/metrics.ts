import { useCallback } from 'react'
import { t } from '@/lib/i18n'
import { useCatalog } from './api/client'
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

/** Metric name, unit, definitions and good direction from the catalog (static labels as fallback). */
export function useMetricInfo(): (id: string) => MetricInfo {
  const catalog = useCatalog()
  return useCallback(
    (id: string) => {
      // Per-goal ids (goal:<id>:<kind>) are not in the catalog; the page names the goal.
      const goal = id.match(/^goal:\d+:(conversions|conversion_rate|revenue)$/)?.[1]
      if (goal) {
        const base = catalog.data?.metrics.find((x) => x.id === goal)
        return {
          id,
          label: base?.name ?? (goal === 'revenue' ? t('Revenue') : (METRICS[goal]?.label ?? goal)),
          unit: goal === 'conversion_rate' ? 'percent' : 'count',
          description: base?.description,
          details: base?.details,
          good: 'up',
        }
      }
      const m = catalog.data?.metrics.find((x) => x.id === id)
      return {
        id,
        label: m?.name ?? METRICS[id]?.label ?? id,
        unit: m?.unit ?? METRICS[id]?.unit ?? 'count',
        description: m?.description,
        details: m?.details,
        good: goodDirectionOf(id, m?.good_direction),
      }
    },
    [catalog.data],
  )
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
