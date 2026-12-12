/** Selectable dashboard ranges (URL search param `range`). */
export const ranges = { '7d': 7, '30d': 30, '90d': 90 } as const
export type RangeKey = keyof typeof ranges

export function isRangeKey(v: unknown): v is RangeKey {
  return typeof v === 'string' && Object.hasOwn(ranges, v)
}

/** Inclusive calendar-date span, both ends YYYY-MM-DD. */
export interface Period {
  from: string
  to: string
}

const ymdFormatters = new Map<string, Intl.DateTimeFormat>()

/** Calendar date (YYYY-MM-DD) of an instant in an IANA timezone; unknown zones fall back to UTC. */
export function ymd(date: Date, timeZone: string): string {
  let f = ymdFormatters.get(timeZone)
  if (!f) {
    const opts = { year: 'numeric', month: '2-digit', day: '2-digit' } as const
    try {
      f = new Intl.DateTimeFormat('en-US', { ...opts, timeZone })
    } catch {
      f = new Intl.DateTimeFormat('en-US', { ...opts, timeZone: 'UTC' })
    }
    ymdFormatters.set(timeZone, f)
  }
  const p = Object.fromEntries(f.formatToParts(date).map((x) => [x.type, x.value]))
  return `${p.year}-${p.month}-${p.day}`
}

/** Shifts a YYYY-MM-DD date by n days (calendar arithmetic, DST-proof). */
export function addDays(day: string, n: number): string {
  const [y = 0, m = 1, d = 1] = day.split('-').map(Number)
  return new Date(Date.UTC(y, m - 1, d + n)).toISOString().slice(0, 10)
}

/**
 * "Last N days" = N complete days ending yesterday (design-system T5: complete days give honest
 * deltas), and the equally long period right before.
 */
export function periods(days: number, today: string): { current: Period; previous: Period } {
  const to = addDays(today, -1)
  const from = addDays(to, -(days - 1))
  return {
    current: { from, to },
    previous: { from: addDays(from, -days), to: addDays(from, -1) },
  }
}

/** Every date of a period, in order. */
export function eachDay({ from, to }: Period): string[] {
  const out: string[] = []
  for (let d = from; d <= to; d = addDays(d, 1)) out.push(d)
  return out
}

/**
 * Normalises a time bucket from a query result to YYYY-MM-DD in the site timezone.
 * Accepts plain dates and RFC 3339 timestamps (with offset or Z); returns '' if unparseable.
 */
export function dayKey(v: unknown, timeZone: string): string {
  if (typeof v === 'string' && /^\d{4}-\d{2}-\d{2}$/.test(v)) return v
  if (typeof v !== 'string' && typeof v !== 'number') return ''
  const d = new Date(v)
  return Number.isNaN(d.getTime()) ? '' : ymd(d, timeZone)
}
