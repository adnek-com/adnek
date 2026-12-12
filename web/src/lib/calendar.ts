/** Calendar math for the date range picker (pure, timezone-free YYYY-MM-DD strings). */

import { t } from '@/lib/i18n'
import { addDays, type Period } from './dates'

const pad = (n: number) => String(n).padStart(2, '0')
export const isoDay = (y: number, m: number, d: number) => `${y}-${pad(m + 1)}-${pad(d)}`

/** 1 = Monday … 7 = Sunday, from Intl week info where the engine has it. */
export function firstDayOfWeek(locale: string): number {
  try {
    const l = new Intl.Locale(locale) as Intl.Locale & {
      getWeekInfo?: () => { firstDay: number }
      weekInfo?: { firstDay: number }
    }
    return l.getWeekInfo?.().firstDay ?? l.weekInfo?.firstDay ?? 1
  } catch {
    return 1
  }
}

/** Weeks of a month (0-based month), padded with null outside the month. */
export function monthGrid(year: number, month: number, weekStart = 1): (string | null)[][] {
  const first = new Date(Date.UTC(year, month, 1))
  const days = new Date(Date.UTC(year, month + 1, 0)).getUTCDate()
  const dow = first.getUTCDay() || 7 // 1..7, Monday = 1
  const lead = (dow - weekStart + 7) % 7
  const cells: (string | null)[] = Array.from({ length: lead }, () => null)
  for (let d = 1; d <= days; d++) cells.push(isoDay(year, month, d))
  while (cells.length % 7) cells.push(null)
  const weeks: (string | null)[][] = []
  for (let i = 0; i < cells.length; i += 7) weeks.push(cells.slice(i, i + 7))
  return weeks
}

/** Weekday order for the header row, as day indices 1..7 (Monday = 1). */
export function weekdayOrder(weekStart = 1): number[] {
  return Array.from({ length: 7 }, (_, i) => ((weekStart - 1 + i) % 7) + 1)
}

export interface Preset extends Period {
  key: string
  label: string
}

const ym = (day: string) => day.split('-').map(Number) as [number, number, number]

/**
 * Presets (§5.4). "Last N days" are complete days ending yesterday (T5); Today / This … include
 * today. `allTimeFrom` is the site's first event day.
 */
export function presets(today: string, allTimeFrom?: string): Preset[] {
  const [y, m] = ym(today)
  const yesterday = addDays(today, -1)
  const lastN = (n: number, key: string): Preset => ({
    key,
    label: t('Last {n} days', { n }),
    from: addDays(yesterday, -(n - 1)),
    to: yesterday,
  })
  const monthStart = isoDay(y, m - 1, 1)
  const prevMonthEnd = addDays(monthStart, -1)
  const [py, pm] = ym(prevMonthEnd)
  const list: Preset[] = [
    { key: 'today', label: t('Today'), from: today, to: today },
    { key: 'yesterday', label: t('Yesterday'), from: yesterday, to: yesterday },
    lastN(7, '7d'),
    lastN(28, '28d'),
    lastN(30, '30d'),
    lastN(90, '90d'),
    { key: 'month', label: t('This month'), from: monthStart, to: today },
    { key: 'last-month', label: t('Last month'), from: isoDay(py, pm - 1, 1), to: prevMonthEnd },
    { key: 'year', label: t('This year'), from: isoDay(y, 0, 1), to: today },
    { key: '12m', label: t('Last 12 months'), from: isoDay(y - 1, m - 1, 1), to: prevMonthEnd },
  ]
  if (allTimeFrom) list.push({ key: 'all', label: t('All time'), from: allTimeFrom, to: today })
  return list
}

/**
 * First-run default (T5): a site whose tracking started inside "Last 30 days" has no complete
 * previous period, and complete days would hide today's (often only) data. Not in the preset list.
 */
export const FIRST_RUN_RANGE = '30d-today'
export function firstRunPreset(today: string): Preset {
  return {
    key: FIRST_RUN_RANGE,
    label: t('Last 30 days incl. today (so far)'),
    from: addDays(today, -29),
    to: today,
  }
}

/** Parses a typed range: "2026-11-01 – 2026-11-30", "2026-11-01 to 2026-11-30", or one day. */
export function parseTypedRange(input: string): Period | null {
  const days = input.match(/\d{4}-\d{2}-\d{2}/g) ?? []
  const valid = days.filter(
    (d) => !Number.isNaN(Date.parse(`${d}T00:00:00Z`)) && addDays(d, 0) === d,
  )
  if (valid.length === 0 || valid.length !== days.length || days.length > 2) return null
  const [a, b = a] = valid as [string, string?]
  return a <= (b as string) ? { from: a, to: b as string } : { from: b as string, to: a }
}

/** Shifts a range by its own length ([ and ] shortcuts). */
export function stepRange({ from, to }: Period, direction: -1 | 1): Period {
  const len =
    Math.round((Date.parse(`${to}T00:00:00Z`) - Date.parse(`${from}T00:00:00Z`)) / 86_400_000) + 1
  return { from: addDays(from, direction * len), to: addDays(to, direction * len) }
}
