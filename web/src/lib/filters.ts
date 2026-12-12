import { joinOr, t } from '@/lib/i18n'
/**
 * Filter chips ↔ the `f` URL param (Matomo segment syntax) ↔ API filters (design-system §5.5).
 * One grammar for chips, URLs, share links, exports, saved segments and Ask adnek.
 *
 *   ==  is            !=  is not        =@  contains     !@  does not contain
 *   =^  starts with   =~  matches (regex, parsed for Matomo compatibility; the API has no regex)
 *   ,   OR            ;   AND           values are percent-encoded
 *
 * Within one chip, values combine with OR ("Country is Germany or Austria"). For negative
 * operators the values combine with AND ("is none of"), which is the only meaningful reading.
 */

export type FilterOp = 'is' | 'is_not' | 'contains' | 'not_contains' | 'starts_with' | 'matches'

export interface FilterChip {
  dimension: string
  op: FilterOp
  values: string[]
}

export interface ApiFilter {
  dimension: string
  op: 'eq' | 'neq' | 'contains' | 'not_contains' | 'starts_with' | 'in' | 'not_in'
  values: string[]
}

const TOKENS: Record<FilterOp, string> = {
  is: '==',
  is_not: '!=',
  contains: '=@',
  not_contains: '!@',
  starts_with: '=^',
  matches: '=~',
}
const NEGATIVE = new Set<FilterOp>(['is_not', 'not_contains'])

export const OP_LABELS: Record<FilterOp, string> = {
  is: t('is'),
  is_not: t('is not'),
  contains: t('contains'),
  not_contains: t('does not contain'),
  starts_with: t('starts with'),
  matches: t('matches'),
}

/** Operators the API can run (offered in the filter builder). */
export const SUPPORTED_OPS: FilterOp[] = ['is', 'is_not', 'contains', 'not_contains', 'starts_with']

const TERM = /^([A-Za-z0-9_.]+)(==|!=|=@|!@|=\^|=~)(.*)$/
const opOf = Object.fromEntries(Object.entries(TOKENS).map(([op, item]) => [item, op])) as Record<
  string,
  FilterOp
>

const enc = (v: string) => encodeURIComponent(v)

/** Chips → segment string, e.g. `country==DE,country==AT;device_type==mobile`. */
export function serializeFilters(chips: FilterChip[]): string {
  return chips
    .filter((c) => c.values.length > 0)
    .map((c) => {
      const terms = c.values.map((v) => `${c.dimension}${TOKENS[c.op]}${enc(v)}`)
      return terms.join(NEGATIVE.has(c.op) ? ';' : ',')
    })
    .join(';')
}

export class FilterSyntaxError extends Error {
  name = 'FilterSyntaxError'
}

/** Segment string → chips. Throws FilterSyntaxError for terms chips cannot represent. */
export function parseFilters(segment: string): FilterChip[] {
  const chips: FilterChip[] = []
  if (!segment.trim()) return chips
  for (const group of segment.split(';')) {
    const terms = group.split(',').map((item) => {
      const m = TERM.exec(item)
      if (!m) throw new FilterSyntaxError(t('Cannot read filter "{item}"', { item }))
      const [, dimension = '', token = '', raw = ''] = m
      let value: string
      try {
        value = decodeURIComponent(raw)
      } catch {
        throw new FilterSyntaxError(t('Bad encoding in "{item}"', { item }))
      }
      return { dimension, op: opOf[token] as FilterOp, value }
    })
    const first = terms[0] as (typeof terms)[number]
    if (terms.some((item) => item.dimension !== first.dimension || item.op !== first.op)) {
      throw new FilterSyntaxError(
        t('OR is only supported between values of one dimension and operator'),
      )
    }
    if (terms.length > 1 && NEGATIVE.has(first.op)) {
      throw new FilterSyntaxError(t('Negative filters combine with ";" (AND), not ","'))
    }
    const prev = chips[chips.length - 1]
    // `country!=DE;country!=AT` is one chip "Country is none of Germany, Austria".
    if (
      prev &&
      NEGATIVE.has(first.op) &&
      prev.op === first.op &&
      prev.dimension === first.dimension
    ) {
      prev.values.push(first.value)
      continue
    }
    chips.push({
      dimension: first.dimension,
      op: first.op,
      values: terms.map((item) => item.value),
    })
  }
  return chips
}

/** Chips → API filters (combined with AND). Throws for operators the API cannot run. */
export function toApiFilters(chips: FilterChip[]): ApiFilter[] {
  return chips
    .filter((c) => c.values.length > 0)
    .map((c) => {
      const many = c.values.length > 1
      switch (c.op) {
        case 'is':
          return { dimension: c.dimension, op: many ? 'in' : 'eq', values: c.values }
        case 'is_not':
          return { dimension: c.dimension, op: many ? 'not_in' : 'neq', values: c.values }
        case 'contains':
        case 'not_contains':
        case 'starts_with':
          if (many)
            throw new FilterSyntaxError(t('"{value}" takes one value', { value: OP_LABELS[c.op] }))
          return { dimension: c.dimension, op: c.op, values: c.values }
        default:
          throw new FilterSyntaxError(t('Regular expressions are not supported yet'))
      }
    })
}

/** Chip text: "Country is Germany or Austria", "Device is none of Mobile, Tablet". */
export function chipLabel(
  chip: FilterChip,
  dimensionName: string,
  valueLabel: (v: string) => string = (v) => v,
): { dimension: string; operator: string; values: string } {
  const labels = chip.values.map(valueLabel)
  if (NEGATIVE.has(chip.op) && labels.length > 1) {
    const operator = chip.op === 'is_not' ? t('is none of') : t('contains none of')
    return { dimension: dimensionName, operator, values: labels.join(', ') }
  }
  const values = joinOr(labels)
  return { dimension: dimensionName, operator: OP_LABELS[chip.op], values }
}
