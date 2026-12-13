import { Link2 } from 'lucide-react'
import type * as React from 'react'
import { useState } from 'react'
import { useShell } from '@/components/layout/shell-context'
import { type Crumb, Toolbar } from '@/components/layout/toolbar'
import { Button, buttonVariants } from '@/components/ui/button'
import { DateRangePicker } from '@/components/ui/date-range-picker'
import { FilterChip as Chip } from '@/components/ui/filter-chip'
import { Menu, MenuContent, MenuItem, MenuTrigger } from '@/components/ui/menu'
import { Popover, PopoverAnchor, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { ExportMenuItems, type PageExport } from '@/features/export/export'
import { SaveSegmentButton, SegmentsMenu } from '@/features/segments/segments-menu'
import { dimensionName } from '@/lib/areas'
import { copyText } from '@/lib/clipboard'
import { screenLabel } from '@/lib/features'
import { chipLabel, type FilterChip } from '@/lib/filters'
import { dimensionValueLabel } from '@/lib/format'
import { t } from '@/lib/i18n'
import { useMediaQuery } from '@/lib/media'
import { usePageTitle } from '@/lib/page-title'
import { cn } from '@/lib/utils'
import { CompareMenu, CompareSelect } from './compare-menu'
import { FilterBuilder } from './filter-builder'
import { useSite } from './site-context'

/**
 * The toolbar of every site page (§5.3): title or breadcrumb · range, compare, Filter · Share.
 * Renders the filter bar row beneath it when chips exist (§5.5).
 */
export function SiteToolbar({
  title,
  crumbs,
  exports,
  actions,
  scope = true,
  compare = true,
  filters = true,
  share = true,
  stack,
}: {
  title: string
  crumbs?: Crumb[]
  /**
   * distribution.md §2: Share › Download CSV / Excel / TSV of the page's main table query (server
   * export, every row) and Download PDF; omitted on pages without a table.
   */
  exports?: PageExport
  /** Trailing head-row actions; Share (unless `share` is false) sits to their left (D8). */
  actions?: React.ReactNode
  /** v3 §2.3: range, compare, Filter, Segments only on pages they affect (off on empty modules). */
  scope?: boolean
  /** Off where a comparison means nothing (Transitions). */
  compare?: boolean
  /** Off on reports that filters and segments do not narrow (Heatmaps: no visitor data; Forms, Media): no Filter, no
   * Segments, no filter bar. */
  filters?: boolean
  /** Off when the page has nothing to share (empty Goals, Funnels, Dashboards list). */
  share?: boolean
  /** Phones: the title on its own line, the actions under it (Toolbar `stack`). */
  stack?: boolean
}) {
  const ctx = useSite()
  // M1/m5: a site without events has nothing to scope or compare: no scope group until the first event.
  // Nothing to share either (§5.13.3).
  scope = scope && Boolean(ctx.site.first_event_at)
  share = share && Boolean(ctx.site.first_event_at)
  usePageTitle(crumbs?.length ? crumbs.map((c) => c.label).join(' › ') : title, ctx.site.name)
  const shell = useShell()
  const tablet = useMediaQuery('(min-width: 768px)')
  // navigation.md §9.1: compare folds into the Filter popover below 34rem of bar width and on phones.
  const fold = !tablet || (shell?.barWidth ?? 1200) < 544
  const [adding, setAdding] = useState(false)
  const ghost = cn(buttonVariants({ variant: 'ghost' }), 'px-2 text-fg data-[state=open]:bg-muted')
  return (
    <>
      <Toolbar
        title={title}
        crumbs={crumbs}
        stack={stack}
        scope={
          scope && (
            <>
              <span data-shortcut="range">
                <DateRangePicker
                  variant="ghost"
                  value={ctx.period}
                  presetKey={ctx.presetKey}
                  today={ctx.today}
                  timeZone={ctx.timezone}
                  onChange={(p, key) => ctx.setPeriod(p, key)}
                />
              </span>
              {!fold && compare && <CompareMenu />}
              {filters && (
                <Popover open={adding} onOpenChange={setAdding}>
                  <PopoverTrigger data-shortcut="filter" className={ghost}>
                    {fold
                      ? `${t('Filters')}${!tablet && ctx.chips.length ? ` (${ctx.chips.length})` : ''}`
                      : t('Filter')}
                  </PopoverTrigger>
                  <PopoverContent
                    align={tablet ? 'start' : 'end'}
                    aria-label={fold ? t('Comparison and filters') : t('Add filter')}
                    className="w-auto max-w-[calc(100vw-1rem)] p-2"
                  >
                    {fold && compare && (
                      <div className="mb-3 flex flex-col gap-1.5 border-b px-1 pb-3">
                        <span id="fold-compare" className="text-headline text-fg-muted">
                          {t('Compare')}
                        </span>
                        <CompareSelect />
                      </div>
                    )}
                    <FilterBuilder
                      onApply={(chip) => {
                        setAdding(false)
                        ctx.setChips([...ctx.chips, chip])
                      }}
                    />
                  </PopoverContent>
                </Popover>
              )}
              {filters && <SegmentsMenu />}
            </>
          )
        }
        actions={
          (actions || share) && (
            <>
              {share && <ShareMenu exports={exports} />}
              {actions}
            </>
          )
        }
      />
      {scope && filters && <FilterBar />}
    </>
  )
}

function ShareMenu({ exports }: { exports?: PageExport }) {
  return (
    <Menu modal={false}>
      <MenuTrigger
        // The head row pulls a trailing ghost 8 px out, so "Share" ends on the content edge (§2.3).
        data-variant="ghost"
        className={cn(buttonVariants({ variant: 'ghost' }), 'px-2 data-[state=open]:bg-muted')}
      >
        {t('Share')}
      </MenuTrigger>
      <MenuContent align="end">
        <MenuItem onSelect={() => copyText(window.location.href, t('Link'))}>
          <Link2 aria-hidden="true" />
          {t('Copy link')}
        </MenuItem>
        {exports && <ExportMenuItems exp={exports} />}
      </MenuContent>
    </Menu>
  )
}

/** §5.5 filter bar: only with ≥ 1 chip. Click edits, × / Backspace removes, "Clear all". */
function FilterBar() {
  const { chips, setChips, filterError } = useSite()
  if (!chips.length && !filterError) return null
  return (
    <section aria-label={t('Filters')} className="-mt-2 mb-4 flex flex-wrap items-center gap-2">
      <SegmentsMenu variant="chip" />
      {chips.map((c, i) => (
        <EditableChip
          key={`${c.dimension}${c.op}${c.values.join()}`}
          chip={c}
          onChange={(next) => setChips(chips.map((x, j) => (j === i ? next : x)))}
          onRemove={() => setChips(chips.filter((_, j) => j !== i))}
        />
      ))}
      {chips.length > 0 && (
        <>
          <SaveSegmentButton />
          <Button variant="ghost" size="sm" onClick={() => setChips([])}>
            {t('Clear all')}
          </Button>
        </>
      )}
      {filterError && (
        <p role="alert" className="text-callout text-danger">
          {t('Filter ignored: {filterError}', { filterError })}
        </p>
      )}
    </section>
  )
}

function EditableChip({
  chip,
  onChange,
  onRemove,
}: {
  chip: FilterChip
  onChange: (c: FilterChip) => void
  onRemove: () => void
}) {
  const [open, setOpen] = useState(false)
  const { site } = useSite()
  const label = chipLabel(chip, screenLabel(dimensionName(chip.dimension), site), (v) =>
    dimensionValueLabel(chip.dimension, v),
  )
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverAnchor>
        <Chip {...label} onEdit={() => setOpen(true)} onRemove={onRemove} />
      </PopoverAnchor>
      <PopoverContent align="start" aria-label={t('Edit filter')} className="w-auto p-2">
        <FilterBuilder
          initial={chip}
          onApply={(next) => {
            setOpen(false)
            onChange(next)
          }}
        />
      </PopoverContent>
    </Popover>
  )
}
