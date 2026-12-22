/**
 * Comparison and trust rules T1–T10 (design-system §4.7) as pure functions.
 * The UI never computes a delta, share or chart total any other way.
 */

import { t } from '@/lib/i18n'
import { addDays, dayKey, eachDay, type Period } from './dates'
import {
  formatCount,
  formatDay,
  formatMetric,
  formatPointsDelta,
  formatRelativeDelta,
  type MetricUnit,
} from './format'

export type GoodDirection = 'up' | 'down' | 'neutral'

// The catalog's good_direction decides (B1, done); 'up' only when a metric is not in the catalog.
export function goodDirectionOf(_metricId: string, fromCatalog?: GoodDirection): GoodDirection {
  return fromCatalog ?? 'up'
}

export interface Comparability {
  /** First day of the comparison period (YYYY-MM-DD). */
  previousFrom: string
  /** Last day of the comparison period (YYYY-MM-DD). */
  previousTo: string
  /** Site's first event day (backend B3); falls back to siteCreated. */
  firstEventDay?: string
  siteCreatedDay?: string
  /** Days with data in the comparison period; undefined = unknown (assume full). */
  previousDaysWithData?: number
  /** Days without data, for the "Partial comparison" note. */
  missingDays?: string[]
}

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

export type NoDeltaReason = 'before-tracking' | 'low-coverage' | 'in-progress' | 'unavailable'

export type Delta =
  | { kind: 'none'; reason: NoDeltaReason; message: string }
  | { kind: 'new' }
  | {
      kind: 'change'
      /** Relative change (fraction) or, for percent metrics, the difference in fraction points. */
      value: number
      mode: 'relative' | 'points'
      direction: 'up' | 'down' | 'flat'
      tone: 'good' | 'bad' | 'neutral'
      /** T2c: set when the comparison period has gaps. */
      partialNote?: string
    }

export interface DeltaInput {
  current: number | undefined
  previous: number | undefined
  unit: MetricUnit
  goodDirection?: GoodDirection
  comparability?: Comparability
  /** T5: the current range includes today and the API cannot align elapsed time yet. */
  inProgress?: boolean
}

function daysInclusive(from: string, to: string): number {
  return (
    Math.round((Date.parse(`${to}T00:00:00Z`) - Date.parse(`${from}T00:00:00Z`)) / 86_400_000) + 1
  )
}

/** T2 a–d: whether a comparison period may be compared at all, and how. */
export function checkComparability(
  c: Comparability,
): { ok: false; reason: NoDeltaReason; message: string } | { ok: true; partialNote?: string } {
  const start = c.firstEventDay ?? c.siteCreatedDay
  if (start && c.previousFrom < start) {
    return {
      ok: false,
      reason: 'before-tracking',
      message: t('Tracking started {start}; no full previous period to compare.', {
        start: formatDay(start),
      }),
    }
  }
  if (c.previousDaysWithData === undefined) return { ok: true }
  const days = daysInclusive(c.previousFrom, c.previousTo)
  const coverage = days > 0 ? c.previousDaysWithData / days : 0
  if (coverage < 0.9) {
    return {
      ok: false,
      reason: 'low-coverage',
      message: t(
        'Not enough data in the previous period ({previousDaysWithData} of {days} days).',
        { previousDaysWithData: c.previousDaysWithData, days },
      ),
    }
  }
  if (coverage < 1) {
    const first = c.missingDays?.[0]
    return {
      ok: true,
      partialNote: first
        ? t('Partial comparison: no data for {first}.', { first: formatDay(first) })
        : t('Partial comparison.'),
    }
  }
  return { ok: true }
}

/**
 * D7 / accept-usability M1: why the compare control must read "No comparison", from the site's
 * first event alone (every page agrees, whatever its panels publish). Undefined = comparable.
 */
export function comparisonBlocked(
  comparison: { from: string; to: string } | undefined,
  firstEventDay: string | undefined,
): string | undefined {
  if (!comparison) return undefined
  if (!firstEventDay) return t('No events yet, so there is nothing to compare.')
  const c = checkComparability({
    previousFrom: comparison.from,
    previousTo: comparison.to,
    firstEventDay,
  })
  return c.ok ? undefined : c.message
}

/** T1–T5, T7: the delta to show for one metric. */
export function computeDelta({
  current,
  previous,
  unit,
  goodDirection = 'up',
  comparability,
  inProgress = false,
}: DeltaInput): Delta {
  if (inProgress)
    return { kind: 'none', reason: 'in-progress', message: t('Today is still in progress.') }
  let partialNote: string | undefined
  if (comparability) {
    const check = checkComparability(comparability)
    if (!check.ok) return { kind: 'none', reason: check.reason, message: check.message }
    partialNote = check.partialNote
  }
  if (
    current === undefined ||
    previous === undefined ||
    !Number.isFinite(current) ||
    !Number.isFinite(previous)
  ) {
    return { kind: 'none', reason: 'unavailable', message: t('No comparison data.') }
  }
  const points = unit === 'percent'
  if (!points && previous === 0)
    return current > 0 ? { kind: 'new' } : flat(partialNote, 'relative')
  const value = points ? current - previous : (current - previous) / previous
  const flatBand = points ? 0.0005 : 0.005
  if (Math.abs(value) < flatBand) return flat(partialNote, points ? 'points' : 'relative')
  const direction = value > 0 ? 'up' : 'down'
  const tone =
    goodDirection === 'neutral'
      ? 'neutral'
      : (direction === 'up') === (goodDirection === 'up')
        ? 'good'
        : 'bad'
  return {
    kind: 'change',
    value,
    mode: points ? 'points' : 'relative',
    direction,
    tone,
    partialNote,
  }
}

function flat(partialNote: string | undefined, mode: 'relative' | 'points'): Delta {
  return { kind: 'change', value: 0, mode, direction: 'flat', tone: 'neutral', partialNote }
}

/** Visible delta text: "+12%", "−3.4 pp", ">999%", "0%", "New" or "–". */
export function deltaText(d: Delta, locale?: string): string {
  if (d.kind === 'none') return '–'
  if (d.kind === 'new') return t('New')
  const text =
    d.mode === 'points' ? formatPointsDelta(d.value, locale) : formatRelativeDelta(d.value, locale)
  return d.partialNote ? `${text}*` : text
}

/** Spoken delta for aria-label: "up 12 percent compared to Oct 12 – Nov 10". */
export function deltaSpoken(d: Delta, comparisonLabel: string, locale?: string): string {
  if (d.kind === 'none') return d.message
  if (d.kind === 'new') return t('new, no value in {comparisonLabel}', { comparisonLabel })
  if (d.direction === 'flat')
    return t('unchanged compared to {comparisonLabel}', { comparisonLabel })
  const text = deltaText({ ...d, partialNote: undefined }, locale).replace(/^[+\-−]/, '')
  return t('{direction} {replace} compared to {comparisonLabel}', {
    direction: d.direction,
    replace: text.replace('%', ' percent').replace('pp', 'percentage points'),
    comparisonLabel,
  })
}

/** T8: share of the period total (not of the top row). */
export function shareOfTotal(value: number, total: number): number {
  return total > 0 && Number.isFinite(value) ? Math.min(1, Math.max(0, value / total)) : 0
}

/** T5: "Last N days" ends yesterday, so a range ending today is in progress. */
export function includesToday(to: string, today: string): boolean {
  return to >= today
}

/** The comparison period of the same length right before [from, to]. */
export function previousPeriod(from: string, to: string): { from: string; to: string } {
  const days = daysInclusive(from, to)
  return { from: addDays(from, -days), to: addDays(from, -1) }
}

/** A custom comparison of another length: how it lines up (undefined when both are equally long). */
export function lengthNote(
  period: { from: string; to: string },
  comparison: { from: string; to: string } | undefined,
): string | undefined {
  if (!comparison) return undefined
  const a = daysInclusive(period.from, period.to)
  const b = daysInclusive(comparison.from, comparison.to)
  if (a === b) return undefined
  return t(
    'The comparison has {b} days, this period {a}: charts line up day by position, totals cover each whole period.',
    { b: formatCount(b), a: formatCount(a) },
  )
}

/**
 * T6: accessible chart summary built from the period aggregate, never from summed daily rows.
 * `points` are the daily values (only used for highest/lowest).
 */
export function chartSummary({
  metricName,
  unit,
  currency,
  from,
  to,
  total,
  points,
  delta,
  comparisonLabel,
  locale,
}: {
  metricName: string
  unit: MetricUnit
  currency?: string
  from: string
  to: string
  total: number | undefined
  points: { day: string; value: number }[]
  delta?: Delta
  comparisonLabel?: string
  locale?: string
}): string {
  const parts = [
    t('{metricName} per day, {from} – {to}', {
      metricName,
      from: formatDay(from, 'medium', locale),
      to: formatDay(to, 'medium', locale),
    }),
  ]
  const totalText =
    unit === 'count'
      ? formatCount(total, 'table', locale)
      : formatMetric(total, unit, 'table', locale, currency)
  parts.push(
    unit === 'count'
      ? t('total {value}', { value: totalText })
      : t('period value {totalText}', { totalText }),
  )
  if (points.length > 0) {
    let hi = points[0] as { day: string; value: number }
    let lo = hi
    for (const p of points) {
      if (p.value > hi.value) hi = p
      if (p.value < lo.value) lo = p
    }
    parts.push(
      t('highest {value} on {day}', {
        value: formatMetric(hi.value, unit, 'table', locale, currency),
        day: formatDay(hi.day, 'axis', locale),
      }),
    )
    parts.push(
      t('lowest {value} on {day}', {
        value: formatMetric(lo.value, unit, 'table', locale, currency),
        day: formatDay(lo.day, 'axis', locale),
      }),
    )
  }
  if (delta && comparisonLabel) parts.push(deltaSpoken(delta, comparisonLabel, locale))
  return `${parts.join(', ')}.`
}
