import { useMemo } from 'react'
import { type Catalog, useCatalog } from '@/lib/api/client'
import { dimensionName } from '@/lib/areas'
import { dimensionValueLabel, formatHour } from '@/lib/format'

export type CatalogDimension = Catalog['dimensions'][number]

/**
 * Catalog dimensions by id (names, descriptions and the fixed `values` of bucketed dimensions).
 * Stable per catalog, so memos built on it (the explorer's chart option) survive re-renders.
 */
export function useDimensions(): Map<string, CatalogDimension> {
  const c = useCatalog()
  return useMemo(() => new Map((c.data?.dimensions ?? []).map((d) => [d.id, d])), [c.data])
}

/** A dimension value as people read it; `siteNames` names the `site` dimension's ids. */
export function valueLabel(
  dimension: string,
  value: unknown,
  siteNames?: Map<string, string>,
): string {
  const s = value === null || value === undefined ? '' : String(value)
  if (dimension === 'site') return siteNames?.get(s) ?? s
  if (dimension === 'visit_hour' && /^\d{2}$/.test(s)) return formatHour(Number(s))
  return dimensionValueLabel(dimension, s)
}

/** The display name of a dimension: the catalog's, else the static label. */
export function useDimensionName(): (id: string) => string {
  const dims = useDimensions()
  return (id) => dims.get(id)?.name ?? dimensionName(id)
}
