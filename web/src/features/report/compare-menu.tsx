import { ChevronDown } from 'lucide-react'
import { useId, useRef, useState } from 'react'
import { buttonVariants } from '@/components/ui/button'
import { RangePanel } from '@/components/ui/date-range-picker'
import {
  Menu,
  MenuContent,
  MenuLabel,
  MenuRadioGroup,
  MenuRadioItem,
  MenuSeparator,
  MenuTrigger,
} from '@/components/ui/menu'
import { Popover, PopoverAnchor, PopoverContent } from '@/components/ui/popover'
import { Select } from '@/components/ui/select'
import { Tooltip } from '@/components/ui/tooltip'
import { comparisonBlocked, lengthNote, previousPeriod } from '@/lib/compare'
import { ymd } from '@/lib/dates'
import { formatDayRange } from '@/lib/format'
import { t } from '@/lib/i18n'
import { type CompareMode, compareModeOf, comparePatch } from '@/lib/search-params'
import { cn } from '@/lib/utils'
import { useSite } from './site-context'

/** Button label of the compare menu (§5.4: "vs previous period"). */
export function compareLabel(
  mode: CompareMode,
  custom: { from: string; to: string } | undefined,
  today: string,
): string {
  if (mode === 'custom' && custom) {
    const sameYear =
      custom.from.slice(0, 4) === today.slice(0, 4) && custom.to.slice(0, 4) === today.slice(0, 4)
    return t('vs {range}', {
      range: formatDayRange(custom.from, custom.to, { withYear: !sameYear }),
    })
  }
  return {
    previous: t('vs previous period'),
    year: t('vs last year'),
    off: t('No comparison'),
    custom: '',
  }[mode]
}

/**
 * §5.4 compare menu: Previous period · Same period last year · Custom range… · No comparison.
 * "Custom range…" opens a calendar anchored to the button (the current period underlined);
 * Apply writes `cfrom`/`cto`. Trust rules (T2a first event, coverage) apply to any range.
 */
export function CompareMenu() {
  const ctx = useSite()
  const mode = compareModeOf(ctx.search)
  const [picking, setPicking] = useState(false)
  const keepFocus = useRef(false)
  // D7: a comparison that can't be drawn says so in this control (no banner); the reason is its
  // tooltip, its description and the menu's first line (touch has no tooltip); the KPIs show no delta. M1: the site's first event decides on
  // every page; a panel's coverage check (published note) only adds to it.
  const firstEventDay = ctx.site.first_event_at
    ? ymd(new Date(ctx.site.first_event_at), ctx.timezone)
    : undefined
  const note =
    mode !== 'off'
      ? (comparisonBlocked(ctx.comparison, firstEventDay) ?? ctx.compareNote)
      : undefined
  // A custom range of another length draws, but the control says how it lines up (tooltip).
  const length = note ? undefined : lengthNote(ctx.period, ctx.comparison)
  const noteId = useId()
  const ghost = cn(
    buttonVariants({ variant: 'ghost' }),
    // Same ink and weight as Filter and Segments: one control group, one look.
    'px-2 text-fg data-[state=open]:bg-muted',
  )
  return (
    <Popover open={picking} onOpenChange={setPicking}>
      <Menu modal={false}>
        <Tooltip content={note ?? length}>
          <PopoverAnchor asChild>
            <MenuTrigger className={ghost} aria-describedby={note || length ? noteId : undefined}>
              {note ? t('No comparison') : compareLabel(mode, ctx.comparison, ctx.today)}
              <ChevronDown aria-hidden="true" className="size-3.5 text-fg-subtle" />
            </MenuTrigger>
          </PopoverAnchor>
        </Tooltip>
        {(note || length) && (
          <span id={noteId} hidden>
            {note ?? length}
          </span>
        )}
        <MenuContent
          onCloseAutoFocus={(e) => {
            if (keepFocus.current) e.preventDefault() // the calendar takes focus
            keepFocus.current = false
          }}
        >
          {note && (
            <>
              <MenuLabel className="max-w-64 text-caption font-normal text-fg-muted">
                {note}
              </MenuLabel>
              <MenuSeparator />
            </>
          )}
          <MenuRadioGroup
            value={mode}
            onValueChange={(v) => {
              if (v === 'custom') {
                keepFocus.current = true
                setPicking(true)
              } else ctx.setSearch(comparePatch(v as CompareMode))
            }}
          >
            <MenuRadioItem value="previous">{t('Previous period')}</MenuRadioItem>
            <MenuRadioItem value="year">{t('Same period last year')}</MenuRadioItem>
            <MenuRadioItem value="custom">{t('Custom range…')}</MenuRadioItem>
            <MenuSeparator />
            <MenuRadioItem value="off">{t('No comparison')}</MenuRadioItem>
          </MenuRadioGroup>
        </MenuContent>
      </Menu>
      <PopoverContent
        align="start"
        aria-label={t('Compare with a custom range')}
        className="w-[min(560px,calc(100vw-1rem))] p-0"
      >
        <RangePanel
          value={ctx.comparison ?? previousPeriod(ctx.period.from, ctx.period.to)}
          reference={ctx.period}
          label={t('Compare with')}
          today={ctx.today}
          timeZone={ctx.timezone}
          presets={[]}
          onPreset={() => {}}
          onApply={(r) => {
            ctx.setSearch(comparePatch('custom', r))
            setPicking(false)
          }}
          onCancel={() => setPicking(false)}
        />
      </PopoverContent>
    </Popover>
  )
}

/**
 * The folded compare control inside the Filters popover (navigation.md §9.1). ponytail: picking a new
 * custom range needs the wide bar; an active one is shown and can be switched off here.
 */
export function CompareSelect() {
  const ctx = useSite()
  const mode = compareModeOf(ctx.search)
  return (
    <Select
      aria-label={t('Compare')}
      value={mode}
      onValueChange={(v) => v !== 'custom' && ctx.setSearch(comparePatch(v as CompareMode))}
      options={[
        { value: 'previous', label: t('Previous period') },
        { value: 'year', label: t('Same period last year') },
        ...(mode === 'custom'
          ? [{ value: 'custom', label: compareLabel(mode, ctx.comparison, ctx.today) }]
          : []),
        { value: 'off', label: t('No comparison') },
      ]}
    />
  )
}
