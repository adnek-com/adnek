/**
 * All number, date and name formatting (design-system §4.8). Every function takes an optional
 * locale so tests are deterministic; by default the current formatting locale is used.
 */

import { t } from '@/lib/i18n'
import { currentLocale } from './locale'
import { REGION_NAMES } from './region-names'

export type MetricUnit = 'count' | 'ratio' | 'percent' | 'seconds' | 'milliseconds' | 'currency'
/** Where a number is shown: compact rules differ per context. */
export type NumberContext = 'table' | 'kpi' | 'kpi-narrow' | 'axis' | 'compact'

export const MISSING = '–'

const cache = new Map<string, Intl.NumberFormat | Intl.DateTimeFormat>()

function nf(locale: string, opts: Intl.NumberFormatOptions): Intl.NumberFormat {
  const key = `n|${locale}|${JSON.stringify(opts)}`
  let f = cache.get(key) as Intl.NumberFormat | undefined
  if (!f) {
    f = new Intl.NumberFormat(locale, opts)
    cache.set(key, f)
  }
  return f
}

function df(locale: string, opts: Intl.DateTimeFormatOptions): Intl.DateTimeFormat {
  const key = `d|${locale}|${JSON.stringify(opts)}`
  let f = cache.get(key) as Intl.DateTimeFormat | undefined
  if (!f) {
    f = new Intl.DateTimeFormat(locale, { timeZone: 'UTC', ...opts })
    cache.set(key, f)
  }
  return f
}

const loc = (locale?: string) => locale ?? currentLocale().locale
const finite = (n: number | null | undefined): n is number =>
  typeof n === 'number' && Number.isFinite(n)

/** The locale's plain-number group and decimal separators. */
function separators(locale: string): Partial<Record<'group' | 'decimal', string>> {
  const out: Partial<Record<'group' | 'decimal', string>> = {}
  // 7 digits: locales with minimum grouping 2 (es, pl) group these too.
  for (const p of nf(locale, {}).formatToParts(1234567.5))
    if (p.type === 'group' || p.type === 'decimal') out[p.type] = p.value
  return out
}

/**
 * Counts: full, or compact above the context's threshold (KPI 999,999; narrow KPI 99,999; axis
 * 9,999; `compact` always: the ledger's figures).
 */
export function formatCount(
  n: number | null | undefined,
  context: NumberContext = 'table',
  locale?: string,
): string {
  if (!finite(n)) return MISSING
  const limit =
    context === 'kpi'
      ? 999_999
      : context === 'kpi-narrow'
        ? 99_999
        : context === 'axis'
          ? 9_999
          : context === 'compact'
            ? -1
            : Infinity
  if (Math.abs(n) > limit) {
    // KPI: up to 3 significant digits (1.24M, 136K); axis: clean ticks (10K, 12.5K); the ledger
    // (`compact`): exactly 3 once abbreviated (§5.13.8, m11: 10,010 → "10.0K", not "10K").
    const f = nf(
      loc(locale),
      context === 'axis'
        ? { notation: 'compact', maximumFractionDigits: 1 }
        : { notation: 'compact', maximumSignificantDigits: 3, ...ledgerDigits(context, n) },
    )
    // UX-05: German has no short form for thousands, so compact 25,269 is "25.300", a rounded figure
    // that reads as exact (and 5,174 "5170" without a separator). Never round without a suffix.
    if (context === 'axis' || abbreviates(f, n)) return f.format(n)
  }
  return nf(loc(locale), { maximumFractionDigits: 0 }).format(n)
}

/** The compact format shortened n with a suffix ("25K", "1,2 Mio."); else it only rounded it. */
const abbreviates = (f: Intl.NumberFormat, n: number) =>
  f.formatToParts(n).some((p) => p.type === 'compact')

/** The ledger keeps trailing zeros of an abbreviated figure ("10.0K"); smaller ones stay whole. */
const ledgerDigits = (context: NumberContext, n: number) =>
  context === 'compact' && Math.abs(n) >= 1000 ? { minimumSignificantDigits: 3 } : {}

/** Ratios keep 2 decimals (3.60). */
export function formatRatio(n: number | null | undefined, locale?: string): string {
  if (!finite(n)) return MISSING
  return nf(loc(locale), { minimumFractionDigits: 2, maximumFractionDigits: 2 }).format(n)
}

/**
 * A fraction as percent: always 1 decimal below 10 % ("2.0%" next to "2.2%"), none from 10 %; never
 * "-0%". A real share too small to show is "< 0.1%", never "0%" (a counted 2 of 4,490 is not zero).
 */
export function formatPercent(fraction: number | null | undefined, locale?: string): string {
  if (!finite(fraction)) return MISSING
  const digits = Math.abs(Number(fraction.toFixed(3))) < 0.1 ? 1 : 0
  const rounded = Number(fraction.toFixed(digits + 2))
  const f = (d: number) =>
    nf(loc(locale), { style: 'percent', minimumFractionDigits: d, maximumFractionDigits: d })
  if (rounded === 0) return fraction > 0 ? `< ${f(1).format(0.001)}` : f(0).format(0)
  return f(digits).format(rounded)
}

/** A p-value: three decimals, "< 0.001" below that. */
export function formatPValue(p: number | null | undefined, locale?: string): string {
  if (!finite(p)) return MISSING
  const f = nf(loc(locale), { minimumFractionDigits: 3, maximumFractionDigits: 3 })
  return p < 0.001 ? `< ${f.format(0.001)}` : f.format(p)
}

/** A fraction as a whole percent, unsigned callers add the arrow ("12%"): ledger deltas and shares. */
export function formatWholePercent(fraction: number | null | undefined, locale?: string): string {
  if (!finite(fraction)) return MISSING
  return nf(loc(locale), { style: 'percent', maximumFractionDigits: 0 }).format(fraction)
}

/** Seconds as 45s · 2m 14s · 1h 05m (German: 45 s · 2 Min. 14 s · 1 Std. 05 Min.). */
export function formatDuration(seconds: number | null | undefined): string {
  if (!finite(seconds)) return MISSING
  const s = Math.max(0, Math.round(seconds))
  if (s < 60) return t('{s}s', { s: String(s) })
  if (s < 3600)
    return t('{m}m {s}s', { m: String(Math.floor(s / 60)), s: String(s % 60).padStart(2, '0') })
  const m = Math.floor(s / 60)
  return t('{h}h {m}m', { h: String(Math.floor(m / 60)), m: String(m % 60).padStart(2, '0') })
}

/** Milliseconds as 180 ms below a second, else seconds with 1-2 decimals (2.4 s, 2.51 s): Web Vitals. */
export function formatMilliseconds(ms: number | null | undefined, locale?: string): string {
  if (!finite(ms)) return MISSING
  const l = loc(locale)
  return ms < 1000
    ? `${nf(l, { maximumFractionDigits: 0 }).format(ms)} ms`
    : `${nf(l, { minimumFractionDigits: 1, maximumFractionDigits: 2 }).format(ms / 1000)} s`
}

/**
 * An amount in a site currency ("€1,234.50"), compact in KPIs above the context's threshold ("€1.24M");
 * KPI amounts from 1,000 have no cents ("€22,349", D20).
 * Without a currency code it is a plain number with 2 decimals.
 */
export function formatMoney(
  v: number | null | undefined,
  currency: string | undefined,
  context: NumberContext = 'table',
  locale?: string,
): string {
  if (!finite(v)) return MISSING
  const l = loc(locale)
  if (!currency) return nf(l, { minimumFractionDigits: 2, maximumFractionDigits: 2 }).format(v)
  try {
    const compact =
      context === 'compact' ||
      (context === 'kpi' && Math.abs(v) > 999_999) ||
      (context === 'kpi-narrow' && Math.abs(v) > 99_999) ||
      (context === 'axis' && Math.abs(v) > 9_999)
    const build = (short: boolean) =>
      nf(l, {
        style: 'currency',
        currency,
        ...(short
          ? { notation: 'compact', maximumSignificantDigits: 3, ...ledgerDigits(context, v) }
          : context === 'axis' ||
              // D20: KPI (and ledger) amounts drop the cents from 1,000 (exact value in the tooltip).
              (context !== 'table' && Math.abs(v) >= 1000)
            ? { maximumFractionDigits: 0, minimumFractionDigits: 0 }
            : {}),
      })
    let f = build(compact)
    // UX-05: no suffix (German thousands) means a rounded figure that reads as exact: show it whole.
    if (compact && context !== 'axis' && !abbreviates(f, v)) f = build(false)
    // ICU's mixed locales (en-DE) keep the language's separators in currency patterns; use the
    // region's number separators like every other figure (full, compact and axis alike), and
    // keep the symbol, the compact suffix and their placement.
    const sep = separators(l)
    return f
      .formatToParts(v)
      .map((p) => (p.type === 'group' || p.type === 'decimal' ? (sep[p.type] ?? p.value) : p.value))
      .join('')
  } catch {
    return `${formatCount(v, context, locale)} ${currency}`
  }
}

/** Any metric value by its catalog unit. Percent values are fractions (0.42 = 42 %). */
export function formatMetric(
  value: number | null | undefined,
  unit: MetricUnit,
  context: NumberContext = 'table',
  locale?: string,
  /** ISO 4217 code for `currency` metrics (the site's). */
  currency?: string,
): string {
  switch (unit) {
    case 'currency':
      return formatMoney(value, currency, context, locale)
    case 'ratio':
      return formatRatio(value, locale)
    case 'percent':
      return formatPercent(value, locale)
    case 'seconds':
      return formatDuration(value)
    case 'milliseconds':
      return formatMilliseconds(value, locale)
    default:
      return formatCount(value, context, locale)
  }
}

/** Relative change shown as a delta (T4): "0%" below 0.5 %, ">999%" from 1000 %, else signed. */
export function formatRelativeDelta(fraction: number, locale?: string): string {
  const a = Math.abs(fraction)
  if (a < 0.005) return nf(loc(locale), { style: 'percent' }).format(0)
  if (a >= 10) return `>${nf(loc(locale), { style: 'percent' }).format(9.99)}`
  return nf(loc(locale), {
    style: 'percent',
    signDisplay: 'exceptZero',
    maximumFractionDigits: a < 0.1 ? 1 : 0,
  }).format(fraction)
}

/** Difference of two percent metrics in percentage points: "+2.1 pp". */
export function formatPointsDelta(diffFraction: number, locale?: string): string {
  const points = Number((diffFraction * 100).toFixed(1))
  if (points === 0) return `${nf(loc(locale), { maximumFractionDigits: 1 }).format(0)} pp`
  return `${nf(loc(locale), { signDisplay: 'exceptZero', maximumFractionDigits: 1 }).format(points)} pp`
}

const utcDate = (day: string) => new Date(`${day}T00:00:00Z`)

/** A YYYY-MM-DD day: axis "Dec 10", tooltip "Wed, Dec 10, 2026", medium "Dec 10, 2026". */
export function formatDay(
  day: string,
  style: 'axis' | 'tooltip' | 'medium' | 'short' = 'axis',
  locale?: string,
): string {
  const d = utcDate(day)
  if (Number.isNaN(d.getTime())) return MISSING
  const opts: Intl.DateTimeFormatOptions =
    style === 'tooltip'
      ? { weekday: 'short', month: 'short', day: 'numeric', year: 'numeric' }
      : style === 'medium'
        ? { month: 'short', day: 'numeric', year: 'numeric' }
        : { month: 'short', day: 'numeric' }
  return df(loc(locale), opts).format(d)
}

/** A moment in a time zone: "Dec 13, 2026, 2:03 PM UTC" (an unknown zone falls back to UTC). */
export function formatDateTime(iso: string, timeZone: string, locale?: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return MISSING
  const opts: Intl.DateTimeFormatOptions = {
    month: 'short',
    day: 'numeric',
    year: 'numeric',
    hour: 'numeric',
    minute: '2-digit',
    timeZoneName: 'short',
  }
  try {
    return df(loc(locale), { ...opts, timeZone }).format(d)
  } catch {
    return df(loc(locale), opts).format(d)
  }
}

/**
 * A moment in the viewer's own time zone, "Mar 10, 2027" (with `time`: "Mar 10, 2027, 2:03 PM"), for
 * account and organization timestamps (tokens, members) that belong to no website.
 */
export function formatDate(
  iso?: string | null,
  { time = false, locale }: { time?: boolean; locale?: string } = {},
): string {
  const d = new Date(iso ?? '')
  if (!iso || Number.isNaN(d.getTime())) return MISSING
  return df(loc(locale), {
    dateStyle: 'medium',
    ...(time ? { timeStyle: 'short' } : {}),
    // The viewer's zone, not the UTC default of df (explicit, so the cache key differs).
    timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone,
  }).format(d)
}

/** The month of a YYYY-MM-DD day: "Oct 2026" (retention cohorts by month). */
export function formatMonth(day: string, locale?: string): string {
  const d = utcDate(day)
  if (Number.isNaN(d.getTime())) return MISSING
  return df(loc(locale), { month: 'short', year: 'numeric' }).format(d)
}

/** An inclusive range: "Nov 11 – Dec 10, 2026" (year shown when `withYear` or years differ). */
export function formatDayRange(
  from: string,
  to: string,
  { withYear = true, locale }: { withYear?: boolean; locale?: string } = {},
): string {
  const a = utcDate(from)
  const b = utcDate(to)
  if (Number.isNaN(a.getTime()) || Number.isNaN(b.getTime())) return MISSING
  const year = withYear || a.getUTCFullYear() !== b.getUTCFullYear()
  const f = df(
    loc(locale),
    year ? { month: 'short', day: 'numeric', year: 'numeric' } : { month: 'short', day: 'numeric' },
  )
  return f.formatRange(a, b)
}

/** Hour bucket label in the locale's 12/24 h convention. */
export function formatHour(hour: number, locale?: string): string {
  return df(loc(locale), { hour: 'numeric' }).format(new Date(Date.UTC(2000, 0, 1, hour)))
}

/** "2 min ago" (realtime and freshness tooltips only). */
export function formatRelativeTime(secondsAgo: number, locale?: string): string {
  const rtf = new Intl.RelativeTimeFormat(loc(locale), { numeric: 'auto', style: 'short' })
  const s = Math.round(secondsAgo)
  if (s < 60) return rtf.format(-s, 'second')
  if (s < 3600) return rtf.format(-Math.round(s / 60), 'minute')
  // UX-18: 23.5 h rounds to a day ("yesterday"), never "24 hr. ago" next to "yesterday".
  if (Math.round(s / 3600) < 24) return rtf.format(-Math.round(s / 3600), 'hour')
  return rtf.format(-Math.round(s / 86400), 'day')
}

const names = new Map<string, Intl.DisplayNames>()
function displayName(type: 'region' | 'language', code: string, uiLanguage?: string): string {
  const lang = uiLanguage ?? currentLocale().uiLanguage
  const key = `${lang}|${type}`
  let d = names.get(key)
  if (!d) {
    d = new Intl.DisplayNames(lang, { type })
    names.set(key, d)
  }
  try {
    return d.of(code) ?? code
  } catch {
    return code
  }
}

/** Country name in the UI language (never the region's language). */
export const countryName = (code: string, uiLanguage?: string) =>
  displayName('region', code, uiLanguage)
export const languageName = (code: string, uiLanguage?: string) =>
  displayName('language', code, uiLanguage)

/** German names of AT, CH and DE regions where they differ from the generated English ones. */
const REGION_NAMES_DE: Record<string, string> = {
  'AT-2': 'Kärnten',
  'AT-3': 'Niederösterreich',
  'AT-4': 'Oberösterreich',
  'AT-6': 'Steiermark',
  'AT-7': 'Tirol',
  'AT-9': 'Wien',
  'CH-FR': 'Freiburg',
  'CH-GE': 'Genf',
  'CH-GR': 'Graubünden',
  'CH-LU': 'Luzern',
  'CH-NE': 'Neuenburg',
  'CH-TI': 'Tessin',
  'CH-VD': 'Waadt',
  'CH-VS': 'Wallis',
  'DE-BY': 'Bayern',
  'DE-HE': 'Hessen',
  'DE-MV': 'Mecklenburg-Vorpommern',
  'DE-NI': 'Niedersachsen',
  'DE-NW': 'Nordrhein-Westfalen',
  'DE-RP': 'Rheinland-Pfalz',
  'DE-SN': 'Sachsen',
  'DE-ST': 'Sachsen-Anhalt',
  'DE-TH': 'Thüringen',
}

/** An ISO 3166-2 region in the UI language (map regions only; other codes stay as they are). */
export const regionName = (code: string, uiLanguage?: string): string =>
  ((uiLanguage ?? currentLocale().uiLanguage) === 'de' && REGION_NAMES_DE[code]) ||
  REGION_NAMES[code] ||
  code

const UNKNOWN_DIMENSIONS = new Set([
  'country',
  'region',
  'city',
  'device_type',
  'os',
  'browser',
  'browser_version',
  'os_version',
  'device_model',
  'screen',
  'language',
  'network_type',
  'sdk',
])

/** Human label for a dimension value (T10): empty values never show as "(none)". */
/** Channel and device type ids in the UI language (the API sends lowercase ids). */
function valueLabel(dimension: string, s: string): string | undefined {
  if (dimension === 'channel' || dimension === 'custom_channel')
    return (
      {
        search: t('Search|channel'),
        direct: t('Direct'),
        social: t('Social|channel'),
        own_websites: t('Own websites'),
        other_websites: t('Other websites'),
        email: t('Email|channel'),
        campaign: t('Campaign'),
      } as Record<string, string>
    )[s]
  if (dimension === 'signed_in')
    return ({ yes: t('Yes'), no: t('No') } as Record<string, string>)[s]
  if (dimension === 'visitor_type')
    return ({ new: t('New|visitor'), returning: t('Returning|visitor') } as Record<string, string>)[
      s
    ]
  if (dimension === 'engagement')
    return ({ engaged: t('Engaged|visit'), bounced: t('Bounced|visit') } as Record<string, string>)[
      s
    ]
  if (dimension === 'visit_weekday') return weekdayName(s)
  if (dimension === 'device_type')
    return (
      {
        desktop: t('Desktop'),
        mobile: t('Mobile'),
        tablet: t('Tablet'),
      } as Record<string, string>
    )[s]
  if (dimension === 'network_type')
    return (
      {
        wifi: t('Wi-Fi'),
        cellular: t('Cellular'),
        ethernet: t('Ethernet'),
        offline: t('Offline'),
        other: t('Other|network'),
      } as Record<string, string>
    )[s]
  // Product names, the same in every language.
  if (dimension === 'platform')
    return (
      {
        ios: 'iOS',
        android: 'Android',
        web: 'Web',
        macos: 'macOS',
        windows: 'Windows',
        linux: 'Linux',
      } as Record<string, string>
    )[s]
  return undefined
}

const WEEKDAYS = ['Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday', 'Sunday']

/** An English weekday name from the API ("Wednesday") in the UI language ("Mittwoch"). */
export function weekdayName(
  day: string,
  style: 'long' | 'short' = 'long',
  locale?: string,
): string | undefined {
  const i = WEEKDAYS.indexOf(day)
  // 2024-01-01 was a Monday.
  return i < 0
    ? undefined
    : df(loc(locale), { weekday: style }).format(new Date(Date.UTC(2024, 0, 1 + i)))
}

export function dimensionValueLabel(
  dimension: string,
  value: unknown,
  uiLanguage?: string,
): string {
  const s = value === null || value === undefined ? '' : String(value)
  if (dimension === 'page_status')
    return s === '' ? t('Found') : s === '404' ? t('404 Not found') : s
  if (s === '') {
    if (dimension === 'referrer_host' || dimension === 'channel' || dimension === 'custom_channel')
      return t('Direct / none')
    if (UNKNOWN_DIMENSIONS.has(dimension)) return t('Unknown')
    return t('Not set')
  }
  if (dimension === 'country' && /^[A-Z]{2}$/.test(s)) return countryName(s, uiLanguage)
  // ISO 3166-2 codes since Dec 2026; older rows hold English names.
  if (dimension === 'region') return regionName(s, uiLanguage)
  if (dimension === 'language' && /^[a-z]{2,3}(-[A-Za-z]{2,4})?$/.test(s))
    return languageName(s, uiLanguage)
  if (s === 'ai_assistant') return t('AI assistant')
  const known = valueLabel(dimension, s)
  if (known) return known
  if (dimension === 'channel' || dimension === 'device_type') {
    const words = s.replaceAll('_', ' ')
    return words.charAt(0).toUpperCase() + words.slice(1)
  }
  return s
}

/** Shortens long URLs/paths in the middle: "/blog/…/self-hosted-analytics". */
export function middleTruncate(s: string, max = 48): string {
  if (s.length <= max) return s
  const keep = max - 1
  const head = Math.ceil(keep * 0.4)
  return `${s.slice(0, head)}…${s.slice(s.length - (keep - head))}`
}
