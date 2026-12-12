/** Map scopes, data join and colour classes of the Locations map. */
import { REGION_MAP_COUNTRIES } from './region-names'

export type GeoScope = 'world' | 'europe' | (string & {})

/** `geo` URL param → scope; unknown values fall back to the world. */
export function parseGeo(v: string | undefined): GeoScope {
  if (v === 'europe') return v
  return v && hasRegionMap(v) ? v : 'world'
}

export const hasRegionMap = (country: string) => REGION_MAP_COUNTRIES.includes(country)
export const isCountryScope = (s: GeoScope) => s !== 'world' && s !== 'europe'
/** Dimension the scope colours. */
export const scopeDimension = (s: GeoScope) => (isCountryScope(s) ? 'region' : 'country')
/** File under /geo/ (also the registerMap name). */
export const mapFile = (s: GeoScope) => (isCountryScope(s) ? s.toLowerCase() : s)

export interface MapDatum {
  /** Feature key: ISO 3166-1 alpha-2 or 3166-2. */
  name: string
  value: number
  /** 0…classes-1, or -1 for no value. */
  cls: number
}

export interface MapJoin {
  /** One datum per feature, regions with a value first (descending): the keyboard order. */
  data: MapDatum[]
  /** Count of features with a value. */
  withValue: number
  /** Metric sum of the empty bucket ("Unknown"). */
  unknown: number
  /** Metric sum of rows matching no feature (tiny countries, historic region names). */
  unmapped: number
  breaks: number[]
}

/**
 * Joins query rows with the scope's feature keys. `outside` keys (e.g. US rows in the Europe view)
 * are ignored rather than counted as unmapped when `viewport` is true.
 */
export function joinRows(
  features: string[],
  rows: Record<string, unknown>[],
  dimension: string,
  metric: string,
  viewport = false,
): MapJoin {
  const keys = new Set(features)
  const values = new Map<string, number>()
  let unknown = 0
  let unmapped = 0
  for (const r of rows) {
    const k = String(r[dimension] ?? '')
    const v = Number(r[metric] ?? 0)
    if (k === '') unknown += v
    else if (keys.has(k)) values.set(k, (values.get(k) ?? 0) + v)
    else if (!viewport) unmapped += v
  }
  const brk = classBreaks([...values.values()].filter((v) => v > 0))
  const data = features.map((name) => {
    const value = values.get(name) ?? 0
    return { name, value, cls: classOf(value, brk) }
  })
  data.sort((a, b) => b.value - a.value || a.name.localeCompare(b.name))
  return {
    data,
    withValue: data.filter((d) => d.value > 0).length,
    unknown,
    unmapped,
    breaks: brk,
  }
}

/** Rounds to 2 significant digits (legend-friendly class edges). */
function nice(v: number): number {
  if (v <= 0) return 0
  const p = 10 ** (Math.floor(Math.log10(v)) - 1)
  return Math.round(v / p) * p
}

/**
 * Upper edges of up to `classes` quantile classes (ascending, unique, last = max). Fewer distinct
 * values than classes → fewer classes.
 */
export function classBreaks(values: number[], classes = 5): number[] {
  if (values.length === 0) return []
  const s = [...values].sort((a, b) => a - b)
  const max = s[s.length - 1] as number
  const out: number[] = []
  for (let i = 1; i < classes; i++) {
    const q = nice(s[Math.min(s.length - 1, Math.floor((i * s.length) / classes))] as number)
    if (q > 0 && q < max && q > (out[out.length - 1] ?? 0)) out.push(q)
  }
  out.push(max)
  return out
}

/** Class of a value: first edge ≥ value; -1 for no value. */
export function classOf(value: number, breaks: number[]): number {
  if (!(value > 0)) return -1
  const i = breaks.findIndex((b) => value <= b)
  return i < 0 ? breaks.length - 1 : i
}

/** Sequential teal, light → dark in light mode, dark → bright in dark mode (maps.md §3). */
export const RAMP = {
  light: ['#cbf6ef', '#65d4c4', '#009c8e', '#00675f', '#003633'],
  dark: ['#004e48', '#007e73', '#29bdac', '#65d4c4', '#cbf6ef'],
}

/** Ramp steps for n classes, spread over the full ramp so 2 classes still contrast. */
export function rampFor(n: number, dark: boolean): string[] {
  const r = dark ? RAMP.dark : RAMP.light
  if (n <= 1) return [r[2] as string]
  return Array.from(
    { length: n },
    (_, i) => r[Math.round((i * (r.length - 1)) / (n - 1))] as string,
  )
}

/** Escapes text for the ECharts HTML tooltip. */
export const escapeHtml = (s: string) =>
  s.replace(
    /[&<>"']/g,
    (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c] as string,
  )
