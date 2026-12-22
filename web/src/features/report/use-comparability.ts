import { useMemo } from 'react'
import { type Query, toRecords, useStats } from '@/lib/api/client'
import { type Comparability, checkComparability } from '@/lib/compare'
import { dayKey, eachDay, type Period, ymd } from '@/lib/dates'
import { usePublishCompareNote, useSite } from './site-context'

/**
 * T2a–c from the site's first event and the previous period's daily figures: a day counts as covered
 * when one of `metrics` is above zero.
 */
export function comparabilityFrom(
  comparison: Period,
  firstEventDay: string | undefined,
  daily: Record<string, unknown>[],
  metrics: string[],
  timezone: string,
): Comparability {
  const withData = new Set(
    daily
      .filter((r) => metrics.some((m) => Number(r[m] ?? 0) > 0))
      .map((r) => dayKey(r.date, timezone)),
  )
  const days = eachDay(comparison)
  return {
    previousFrom: comparison.from,
    previousTo: comparison.to,
    firstEventDay,
    previousDaysWithData: days.filter((d) => withData.has(d)).length,
    missingDays: days.filter((d) => !withData.has(d)),
  }
}

/**
 * The one comparison check of every page (design-system §4.7): no deltas against days before the
 * site's first event or against a previous period with under 90 % of its days covered. Undefined
 * without a comparison and while the check still loads: show no delta then. A blocked comparison is
 * named by the compare control (D7).
 */
export function useComparability(
  metrics: string[] = ['visits'],
  filters?: Query['filters'],
): Comparability | undefined {
  const { site, base, comparison, timezone } = useSite()
  const scoped = filters ?? base.filters
  const daily = useStats(
    comparison
      ? {
          site_ids: base.site_ids,
          timezone,
          ...(scoped?.length ? { filters: scoped } : {}),
          ...comparison,
          metrics,
          interval: 'day',
        }
      : undefined,
  )
  const firstEventDay = site.first_event_at
    ? ymd(new Date(site.first_event_at), timezone)
    : undefined
  const ids = metrics.join()
  const result = useMemo<Comparability | undefined>(() => {
    if (!comparison) return undefined
    // Before tracking started: known without the daily figures.
    const early = { previousFrom: comparison.from, previousTo: comparison.to, firstEventDay }
    if (!checkComparability(early).ok) return early
    if (!daily.data) return undefined
    return comparabilityFrom(
      comparison,
      firstEventDay,
      toRecords(daily.data),
      ids.split(','),
      timezone,
    )
  }, [comparison, firstEventDay, daily.data, ids, timezone])
  const check = result ? checkComparability(result) : undefined
  usePublishCompareNote(check && !check.ok ? check.message : undefined)
  return result
}
