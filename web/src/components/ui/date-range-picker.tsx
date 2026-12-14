import { Calendar, ChevronDown, ChevronLeft, ChevronRight } from 'lucide-react'
import type * as React from 'react'
import { useEffect, useId, useMemo, useRef, useState } from 'react'
import {
  firstDayOfWeek,
  firstRunPreset,
  isoDay,
  monthGrid,
  type Preset,
  parseTypedRange,
  presets,
  weekdayOrder,
} from '@/lib/calendar'
import { addDays, type Period } from '@/lib/dates'
import { formatDay, formatDayRange } from '@/lib/format'
import { t } from '@/lib/i18n'
import { currentLocale } from '@/lib/locale'
import { cn } from '@/lib/utils'
import { Button, buttonVariants } from './button'
import { Popover, PopoverContent, PopoverTrigger } from './popover'
import { Tooltip } from './tooltip'

/**
 * §5.4 DateRangePicker. The button always shows absolute dates (preset name in the tooltip).
 * Presets apply immediately and close; Cancel/Apply only for a custom range (calendar or typed).
 */
export function DateRangePicker({
  value,
  onChange,
  today,
  timeZone,
  allTimeFrom,
  presetKey,
  variant = 'secondary',
  className,
}: {
  value: Period
  onChange: (range: Period, presetKey?: string) => void
  /** Today in the site time zone (YYYY-MM-DD). */
  today: string
  timeZone: string
  allTimeFrom?: string
  /** Key of the active preset, for the tooltip and the check mark. */
  presetKey?: string
  /** `ghost` in the navigation bar (navigation.md §4). */
  variant?: 'secondary' | 'ghost'
  className?: string
}) {
  const [open, setOpen] = useState(false)
  const list = useMemo(() => presets(today, allTimeFrom), [today, allTimeFrom])
  const active = [...list, firstRunPreset(today)].find((p) => p.key === presetKey)
  const sameYear =
    value.from.slice(0, 4) === today.slice(0, 4) && value.to.slice(0, 4) === today.slice(0, 4)
  const label = formatDayRange(value.from, value.to, { withYear: !sameYear })
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <Tooltip
        content={`${active ? `${active.label} · ` : ''}${t('Times in {timeZone}', { timeZone })}`}
      >
        <PopoverTrigger
          className={cn(
            buttonVariants({ variant }),
            'tabular-nums',
            variant === 'ghost' && 'px-2 text-fg data-[state=open]:bg-muted',
            className,
          )}
        >
          {variant === 'secondary' && <Calendar aria-hidden="true" />}
          {label}
          {variant === 'ghost' && (
            <ChevronDown aria-hidden="true" className="size-3.5 text-fg-subtle" />
          )}
        </PopoverTrigger>
      </Tooltip>
      <PopoverContent align="start" className="w-[min(680px,calc(100vw-1rem))] p-0">
        <RangePanel
          key={String(open)}
          value={value}
          today={today}
          timeZone={timeZone}
          presets={list}
          presetKey={presetKey}
          onPreset={(p) => {
            onChange({ from: p.from, to: p.to }, p.key)
            setOpen(false)
          }}
          onApply={(r) => {
            onChange(r)
            setOpen(false)
          }}
          onCancel={() => setOpen(false)}
        />
      </PopoverContent>
    </Popover>
  )
}

/**
 * Presets (optional), typed input and 2-month calendar. Also the custom comparison picker, which
 * passes no presets and the current period as `reference` (marked in the calendar).
 */
export function RangePanel({
  value,
  today,
  timeZone,
  presets: list,
  presetKey,
  onPreset,
  onApply,
  onCancel,
  reference,
  label = t('Custom range'),
}: {
  value: Period
  today: string
  timeZone: string
  presets: Preset[]
  presetKey?: string
  onPreset: (p: Preset) => void
  onApply: (r: Period) => void
  onCancel: () => void
  /** A second range drawn underlined, e.g. the current period while picking a comparison. */
  reference?: Period
  label?: string
}) {
  const id = useId()
  const [draft, setDraft] = useState<{ from: string; to?: string } | null>(null)
  const [typed, setTyped] = useState('')
  const [typedError, setTypedError] = useState(false)
  const [end, setEnd] = useState(() => value.to.slice(0, 7))
  const weekStart = firstDayOfWeek(currentLocale().locale)
  const custom = draft !== null
  const range: { from: string; to?: string } = draft ?? value

  function pick(day: string) {
    if (!draft || draft.to) setDraft({ from: day })
    else setDraft(day < draft.from ? { from: day, to: draft.from } : { from: draft.from, to: day })
  }

  function commitTyped() {
    if (!typed.trim()) return
    const r = parseTypedRange(typed)
    setTypedError(!r || r.to > today)
    if (r && r.to <= today) {
      setDraft(r)
      setEnd(r.to.slice(0, 7))
    }
  }

  const [ey, em] = end.split('-').map(Number) as [number, number]
  const months = [em === 1 ? [ey - 1, 11] : [ey, em - 2], [ey, em - 1]] as [number, number][]

  return (
    <div className="flex flex-col sm:flex-row">
      {list.length > 0 && (
        <ul className="flex shrink-0 flex-row gap-1 overflow-x-auto border-b p-2 [scrollbar-width:none] sm:w-40 sm:flex-col sm:overflow-visible sm:border-r sm:border-b-0">
          {list.map((p) => (
            <li key={p.key} className="shrink-0">
              <button
                type="button"
                onClick={() => onPreset(p)}
                aria-current={p.key === presetKey && !custom ? 'true' : undefined}
                className="flex min-h-(--control-h) w-full items-center rounded-sm px-2 text-left text-body whitespace-nowrap hover:bg-muted aria-[current]:bg-selected aria-[current]:font-semibold"
              >
                {p.label}
              </button>
            </li>
          ))}
        </ul>
      )}
      <div className="flex min-w-0 flex-1 flex-col gap-3 p-3">
        <div className="flex flex-col gap-1">
          <label htmlFor={`${id}-typed`} className="text-headline text-fg">
            {label}
          </label>
          <input
            id={`${id}-typed`}
            value={typed}
            placeholder={`${range.from} – ${range.to ?? range.from}`}
            onChange={(e) => setTyped(e.target.value)}
            onBlur={commitTyped}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault()
                commitTyped()
              }
            }}
            aria-invalid={typedError || undefined}
            aria-describedby={typedError ? `${id}-error` : undefined}
            className="min-h-(--control-h) rounded-md border border-border-input bg-card px-2.5 font-mono text-callout tabular-nums aria-invalid:border-danger"
          />
          {typedError && (
            <p id={`${id}-error`} className="text-callout text-danger">
              {t('Use YYYY-MM-DD – YYYY-MM-DD, ending today or earlier.')}
            </p>
          )}
        </div>
        <div className="flex items-center justify-between">
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={t('Previous month')}
            onClick={() => setEnd(isoDay(ey, em - 2, 1).slice(0, 7))}
          >
            <ChevronLeft aria-hidden="true" />
          </Button>
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={t('Next month')}
            disabled={end >= today.slice(0, 7)}
            onClick={() => setEnd(isoDay(ey, em, 1).slice(0, 7))}
          >
            <ChevronRight aria-hidden="true" />
          </Button>
        </div>
        <div className="grid gap-4 sm:grid-cols-2">
          {months.map(([y, m], i) => (
            <Month
              key={`${y}-${m}`}
              year={y}
              month={m}
              weekStart={weekStart}
              today={today}
              range={range}
              reference={reference}
              onPick={pick}
              className={i === 0 ? 'max-sm:hidden' : undefined}
            />
          ))}
        </div>
        <div className="flex flex-wrap items-center justify-between gap-3 border-t pt-3">
          <span className="text-callout text-fg-muted">
            {reference &&
              `${t('Current period {range} (underlined)', { range: formatDayRange(reference.from, reference.to) })} · `}
            {t('Times in {timeZone}', { timeZone })}
          </span>
          {custom && (
            <div className="flex gap-3">
              <Button variant="ghost" onClick={onCancel}>
                {t('Cancel')}
              </Button>
              <Button
                variant="primary"
                disabled={!draft}
                onClick={() => draft && onApply({ from: draft.from, to: draft.to ?? draft.from })}
              >
                {t('Apply')}
              </Button>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}

function Month({
  year,
  month,
  weekStart,
  today,
  range,
  reference,
  onPick,
  className,
}: {
  year: number
  month: number
  weekStart: number
  today: string
  range: { from: string; to?: string }
  reference?: Period
  onPick: (day: string) => void
  className?: string
}) {
  const weeks = monthGrid(year, month, weekStart)
  const { locale } = currentLocale()
  const title = new Intl.DateTimeFormat(locale, {
    month: 'long',
    year: 'numeric',
    timeZone: 'UTC',
  }).format(new Date(Date.UTC(year, month, 1)))
  const weekday = new Intl.DateTimeFormat(locale, { weekday: 'narrow', timeZone: 'UTC' })
  const weekdayLong = new Intl.DateTimeFormat(locale, { weekday: 'long', timeZone: 'UTC' })
  const days = weeks.flat().filter((d): d is string => d !== null)
  const selectable = days.filter((d) => d <= today)
  const initial = selectable.includes(range.to ?? range.from)
    ? (range.to ?? range.from)
    : (selectable.at(-1) ?? days[0])
  const [focus, setFocus] = useState(initial)
  const refs = useRef(new Map<string, HTMLButtonElement>())
  const moved = useRef(false)
  useEffect(() => {
    if (moved.current && focus) refs.current.get(focus)?.focus()
  }, [focus])

  function onKeyDown(e: React.KeyboardEvent, day: string) {
    const delta = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 }[e.key]
    if (delta === undefined) return
    e.preventDefault()
    const next = addDays(day, delta)
    if (days.includes(next) && next <= today) {
      moved.current = true
      setFocus(next)
    }
  }

  const to = range.to ?? range.from
  return (
    <div className={className}>
      <p className="mb-1 text-center text-headline text-fg">{title}</p>
      <table aria-label={title} className="w-full border-collapse">
        <thead>
          <tr>
            {weekdayOrder(weekStart).map((d) => {
              const date = new Date(Date.UTC(2024, 0, d)) // 2024-01-01 is a Monday
              return (
                <th
                  key={d}
                  scope="col"
                  abbr={weekdayLong.format(date)}
                  className="h-7 text-caption font-medium text-fg-subtle"
                >
                  {weekday.format(date)}
                </th>
              )
            })}
          </tr>
        </thead>
        <tbody>
          {weeks.map((w) => (
            <tr key={w.find(Boolean) ?? ''}>
              {w.map((day, i) => {
                // biome-ignore lint/suspicious/noArrayIndexKey: padding cells have no identity.
                if (!day) return <td key={`e${i}`} />
                const disabled = day > today
                const isEnd = day === range.from || day === to
                const inRange = day > range.from && day < to
                const inRef = reference && day >= reference.from && day <= reference.to
                return (
                  <td key={day} className={cn('p-0 text-center', inRange && 'bg-selected')}>
                    <button
                      ref={(el) => {
                        if (el) refs.current.set(day, el)
                      }}
                      type="button"
                      tabIndex={day === focus ? 0 : -1}
                      disabled={disabled}
                      aria-label={[
                        formatDay(day, 'tooltip'),
                        inRange && t('in range'),
                        inRef && t('in current period'),
                      ]
                        .filter(Boolean)
                        .join(', ')}
                      aria-pressed={isEnd}
                      aria-current={day === today ? 'date' : undefined}
                      onClick={() => onPick(day)}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' || e.key === ' ') return
                        onKeyDown(e, day)
                      }}
                      onFocus={() => setFocus(day)}
                      className={cn(
                        'relative mx-auto inline-flex size-(--day-h) items-center justify-center rounded-full text-body tabular-nums hover:bg-muted focus-visible:-outline-offset-2',
                        'disabled:cursor-not-allowed disabled:text-fg-subtle disabled:hover:bg-transparent',
                        isEnd && 'bg-primary text-primary-fg hover:bg-primary-hover',
                        day === today && 'font-semibold',
                        inRef && 'underline decoration-2 underline-offset-4',
                      )}
                    >
                      {Number(day.slice(8))}
                      {day === today && (
                        <span
                          aria-hidden="true"
                          className={cn(
                            'absolute bottom-1 left-1/2 size-0.5 -translate-x-1/2 rounded-full',
                            isEnd ? 'bg-primary-fg' : 'bg-primary',
                          )}
                        />
                      )}
                    </button>
                  </td>
                )
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
