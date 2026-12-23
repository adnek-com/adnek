import { useNavigate } from '@tanstack/react-router'
import { createContext, useCallback, useContext, useEffect, useMemo, useState } from 'react'
import type { Query, Site } from '@/lib/api/client'
import { stepRange } from '@/lib/calendar'
import type { Period } from '@/lib/dates'
import { type FilterChip, serializeFilters } from '@/lib/filters'
import {
  type CompareMode,
  compareModeOf,
  comparePatch,
  type SiteSearch,
  siteState,
  siteToday,
} from '@/lib/search-params'
import { clickShortcutTarget, useSingleKeys } from '@/lib/shortcuts'

export interface SiteContextValue {
  site: Site
  sites: Site[]
  search: SiteSearch
  timezone: string
  today: string
  period: Period
  presetKey?: string
  /** Undefined when comparison is off. */
  comparison?: Period
  chips: FilterChip[]
  filterError?: string
  /** site_ids + timezone + filters for every query of the page. */
  base: Pick<Query, 'site_ids' | 'timezone' | 'filters'>
  /** Patches the URL search; every call is one history entry (§5.6). */
  setSearch: (patch: Partial<SiteSearch> & Record<string, unknown>) => void
  setChips: (chips: FilterChip[]) => void
  setPeriod: (p: Period, presetKey?: string) => void
  /**
   * D7: why the comparison can't be drawn ("Tracking started 10 Nov; …"), published by the page's
   * KPI strip. The compare control then reads "No comparison" with this as its tooltip.
   */
  compareNote?: string
  setCompareNote: (note: string | undefined) => void
}

const Ctx = createContext<SiteContextValue | null>(null)

export function useSite(): SiteContextValue {
  const v = useContext(Ctx)
  if (!v) throw new Error('useSite outside a site route')
  return v
}

/** D7: publishes why the comparison can't be drawn to the compare control; cleared on unmount. */
export function usePublishCompareNote(note: string | undefined) {
  const { setCompareNote } = useSite()
  useEffect(() => {
    setCompareNote(note)
    return () => setCompareNote(undefined)
  }, [note, setCompareNote])
}

export function SiteProvider({
  site,
  sites,
  search,
  children,
}: {
  site: Site
  sites: Site[]
  search: SiteSearch
  children: React.ReactNode
}) {
  const navigate = useNavigate()
  const today = siteToday(site)
  const [compareNote, setCompareNote] = useState<string>()

  const setSearch = useCallback(
    (patch: Partial<SiteSearch> & Record<string, unknown>) =>
      navigate({
        to: '.',
        search: (prev: SiteSearch) => {
          const next: Record<string, unknown> = { ...prev, ...patch }
          for (const k of Object.keys(next)) if (next[k] === undefined) delete next[k]
          return next
        },
      }),
    [navigate],
  )

  const value = useMemo<SiteContextValue>(() => {
    const { defaultKey, ...state } = siteState(site, search, today)
    return {
      site,
      sites,
      search,
      today,
      ...state,
      setSearch,
      setChips: (next) => setSearch({ f: serializeFilters(next) || undefined }),
      setPeriod: (p, key) =>
        setSearch(
          key
            ? { range: key === defaultKey ? undefined : key, from: undefined, to: undefined }
            : { range: undefined, from: p.from, to: p.to },
        ),
      compareNote,
      setCompareNote,
    }
  }, [site, sites, search, today, setSearch, compareNote])

  return (
    <Ctx.Provider value={value}>
      <SiteShortcuts />
      {children}
    </Ctx.Provider>
  )
}

/** Period and comparison shortcuts (need the site's period): [ ] t c d f. */
function SiteShortcuts() {
  const ctx = useSite()
  useSingleKeys({
    '[': () => ctx.setPeriod(stepRange(ctx.period, -1)),
    ']': () => {
      const next = stepRange(ctx.period, 1)
      if (next.from <= ctx.today) ctx.setPeriod(next)
    },
    t: () => ctx.setPeriod({ from: ctx.today, to: ctx.today }, 'today'),
    c: () => {
      const order: CompareMode[] = ['previous', 'year', 'off'] // custom → previous
      const i = order.indexOf(compareModeOf(ctx.search))
      ctx.setSearch(comparePatch(order[(i + 1) % order.length] ?? 'previous'))
    },
    d: () => clickShortcutTarget('range'),
    f: () => clickShortcutTarget('filter'),
  })
  return null
}

/** Adds a filter in place (row click, §5.6). An "is" chip on the same dimension is replaced. */
export function withChip(chips: FilterChip[], chip: FilterChip): FilterChip[] {
  const rest = chips.filter((c) => !(c.dimension === chip.dimension && c.op === chip.op))
  return [...rest, chip]
}
