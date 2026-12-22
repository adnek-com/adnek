import { useSearch } from '@tanstack/react-router'
import { useId, useState } from 'react'
import { Card, CardContent, CardHeader } from '@/components/ui/card'
import { EmptyState } from '@/components/ui/empty-state'
import { Input, Label } from '@/components/ui/input'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { useGoals } from '@/features/goals/goals-api'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { UserIdsEmpty } from '@/features/tracking/drops'
import { ApiError, toRecords, useStats } from '@/lib/api/client'
import { formatCount, formatDay, formatMonth, formatPercent } from '@/lib/format'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import {
  type By,
  type Condition,
  type Granularity,
  parseCondition,
  type RetentionResult,
  serializeCondition,
  shade,
  useRetention,
} from './retention-api'

/** The longest entry range per granularity (the API's limit), in days. */
const MAX_DAYS: Record<Granularity, number> = { day: 92, week: 371, month: 731 }

export interface RetentionSearch {
  by?: 'user'
  g?: 'day' | 'month'
  entry?: string
  ret?: string
}

/**
 * Behavior › Retention: people grouped by the period of their first entry action, and per later
 * period the share that came back. People are consented visitors or user ids; cookieless ids rotate
 * daily and never count. Definition and granularity are URL state (`by`, `g`, `entry`, `ret`).
 */
export function RetentionPage() {
  const { site, base, period, setSearch } = useSite()
  const s = useSearch({ strict: false }) as RetentionSearch
  const by: By = s.by === 'user' ? 'user' : 'visitor'
  const g: Granularity = s.g ?? 'week'
  const entry = parseCondition(s.entry, 'first_visit')
  const ret = parseCondition(s.ret, 'any_visit')
  const days = Math.round((Date.parse(period.to) - Date.parse(period.from)) / 86_400_000) + 1
  const tooLong = days > MAX_DAYS[g]
  const q = useRetention(
    site.id,
    {
      from: period.from,
      to: period.to,
      timezone: base.timezone,
      granularity: g,
      by,
      entry,
      return: ret,
      ...(base.filters?.length ? { filters: base.filters } : {}),
    },
    !tooLong,
  )
  const set = (patch: Partial<Record<keyof RetentionSearch, string | undefined>>) =>
    setSearch(patch)

  let body: React.ReactNode
  if (tooLong) {
    body = (
      <EmptyState title={t('This range is too long for {unit} cohorts', { unit: unitName(g) })}>
        {t('Pick up to {days} days or a longer period length.', { days: MAX_DAYS[g] })}
      </EmptyState>
    )
  } else if (q.isPending) {
    body = <Skeleton className="m-(--card-p) h-64" />
  } else if (q.isError) {
    body = (
      <EmptyState
        error
        title={t("Retention couldn't load")}
        onRetry={() => q.refetch()}
        details={q.error instanceof Error ? q.error.message : undefined}
      >
        {q.error instanceof ApiError && q.error.status === 429
          ? t('Too many queries right now; try again in a few seconds.')
          : undefined}
      </EmptyState>
    )
  } else if (q.data.people === 0) {
    body = <NobodyQualifies result={q.data} siteId={site.kind === 'group' ? undefined : site.id} />
  } else {
    body = <CohortTable result={q.data} busy={q.isPlaceholderData} />
  }

  return (
    <>
      <SiteToolbar title={t('Retention')} compare={false} />
      <p className="mb-3 text-caption text-fg-muted">
        {by === 'user'
          ? t('Counts signed-in users by their user ID, across devices.')
          : t(
              'Counts visitors who agreed to be recognised. Without consent the visitor id changes every day, so those visitors can’t return in a later period and are left out. Use user IDs to follow signed-in users.',
            )}
      </p>
      <Card>
        <CardHeader className="items-end pb-3">
          <Definition
            by={by}
            entry={entry}
            ret={ret}
            group={site.kind === 'group'}
            siteId={site.id}
            onBy={(v) => set({ by: v === 'user' ? 'user' : undefined })}
            onEntry={(c) => set({ entry: serializeCondition(c) })}
            onReturn={(c) => set({ ret: serializeCondition(c) })}
          />
          <SegmentedControl
            label={t('Period length')}
            value={g}
            onValueChange={(v) => set({ g: v === 'week' ? undefined : v })}
            options={[
              { value: 'day', label: t('Days') },
              { value: 'week', label: t('Weeks') },
              { value: 'month', label: t('Months') },
            ]}
          />
        </CardHeader>
        <CardContent className="px-0 pb-0">{body}</CardContent>
      </Card>
    </>
  )
}

const unitName = (g: Granularity) =>
  g === 'day' ? t('daily') : g === 'week' ? t('weekly') : t('monthly')

/** Who counts, what starts a cohort and what counts as coming back. */
function Definition({
  by,
  entry,
  ret,
  group,
  siteId,
  onBy,
  onEntry,
  onReturn,
}: {
  by: By
  entry: Condition
  ret: Condition
  /** A group has no goals of its own. */
  group: boolean
  siteId: number
  onBy: (v: By) => void
  onEntry: (c: Condition) => void
  onReturn: (c: Condition) => void
}) {
  const goals = (useGoals(group ? undefined : siteId).data ?? []).filter((x) => !x.archived)
  const goalOptions = goals.map((x) => ({
    value: `goal_id:${x.id}`,
    label: t('Goal: {name}', { name: x.name }),
  }))
  return (
    <div className="flex flex-wrap items-end gap-x-4 gap-y-3">
      <div className="flex flex-col gap-1.5">
        <span aria-hidden="true" className="text-headline text-fg">
          {t('People')}
        </span>
        <SegmentedControl
          label={t('People')}
          value={by}
          onValueChange={onBy}
          options={[
            { value: 'visitor', label: t('Visitors with consent') },
            { value: 'user', label: t('Users') },
          ]}
        />
      </div>
      <ConditionField
        label={t('Starts with')}
        all={{ value: 'first_visit', label: t('First visit') }}
        goals={goalOptions}
        value={entry}
        onChange={onEntry}
      />
      <ConditionField
        label={t('Comes back with')}
        all={{ value: 'any_visit', label: t('Any visit') }}
        goals={goalOptions}
        value={ret}
        onChange={onReturn}
      />
    </div>
  )
}

/** One condition: a select (visit, custom event, goals) plus the event name when it is an event. */
function ConditionField({
  label,
  all,
  goals,
  value,
  onChange,
}: {
  label: string
  all: { value: 'first_visit' | 'any_visit'; label: string }
  goals: { value: string; label: string }[]
  value: Condition
  onChange: (c: Condition) => void
}) {
  const id = useId()
  // A chosen event without a name stays local until the name is entered.
  const [naming, setNaming] = useState(false)
  const event = naming || value.type === 'event_name'
  const selected = event
    ? 'event_name'
    : value.type === 'goal_id'
      ? `goal_id:${value.value}`
      : all.value
  return (
    <div className="flex items-end gap-2">
      <div className="flex w-48 flex-col gap-1.5">
        <Label htmlFor={id}>{label}</Label>
        <Select
          id={id}
          value={selected}
          onValueChange={(v) => {
            setNaming(v === 'event_name')
            if (v.startsWith('goal_id:')) onChange({ type: 'goal_id', value: v.slice(8) })
            else if (v === all.value) onChange({ type: all.value })
          }}
          options={[all, { value: 'event_name', label: t('Custom event…') }, ...goals]}
        />
      </div>
      {event && (
        <EventName
          label={t('{label}: event name', { label })}
          value={value.type === 'event_name' ? (value.value ?? '') : ''}
          onCommit={(name) => {
            setNaming(!name)
            onChange(name ? { type: 'event_name', value: name } : { type: all.value })
          }}
        />
      )}
    </div>
  )
}

/** Event name field: suggestions from the period's events, committed on Enter or blur. */
function EventName({
  label,
  value,
  onCommit,
}: {
  label: string
  value: string
  onCommit: (v: string) => void
}) {
  const id = useId()
  // Undefined until typed in: the field then shows the committed value.
  const [draft, setText] = useState<string>()
  const text = draft ?? value
  const { base, period } = useSite()
  const names = useStats({
    site_ids: base.site_ids,
    timezone: base.timezone,
    ...period,
    metrics: ['events'],
    dimensions: ['event_name'],
    limit: 50,
  })
  const commit = () => {
    if (text.trim() !== value) onCommit(text.trim())
    setText(undefined)
  }
  return (
    <div className="w-44">
      <Input
        aria-label={label}
        list={`${id}-names`}
        value={text}
        autoFocus={!value}
        placeholder={t('e.g. workout')}
        onChange={(e) => setText(e.target.value)}
        onBlur={commit}
        onKeyDown={(e) => e.key === 'Enter' && commit()}
        autoComplete="off"
      />
      <datalist id={`${id}-names`}>
        {(names.data ? toRecords(names.data) : []).map((r) => (
          <option key={String(r.event_name)} value={String(r.event_name)} />
        ))}
      </datalist>
    </div>
  )
}

function NobodyQualifies({ result, siteId }: { result: RetentionResult; siteId?: number }) {
  if (result.by === 'user' && siteId !== undefined) return <UserIdsEmpty siteId={siteId} />
  if (result.by === 'user')
    return (
      <EmptyState title={t('No user IDs in this period')}>
        {t('Retention by user needs websites or apps that keep user IDs, with consent.')}
      </EmptyState>
    )
  const cookieless = result.cookieless_visitors ?? 0
  return (
    <EmptyState title={t('No visitors with consent in this period')}>
      {cookieless > 0
        ? t(
            '{count} visitors came without consent. Their visitor id changes every day, so they can’t be followed from one period to the next. Retention needs consent or user IDs.',
            { count: cookieless },
          )
        : t(
            'Retention needs visitors who agreed to be recognised, or user IDs. Widen the date range or check the start condition.',
          )}
    </EmptyState>
  )
}

/** The cohort table: rows are cohort periods, columns the periods after; cells shaded by rate. */
export function CohortTable({ result, busy }: { result: RetentionResult; busy?: boolean }) {
  const g = result.granularity as Granularity
  const periods = Array.from({ length: result.periods }, (_, i) => i + 1)
  const max = Math.max(0, ...result.cohorts.flatMap((c) => c.cells.map((x) => x.rate)))
  const head = (n: number) =>
    g === 'day' ? t('Day {n}', { n }) : g === 'week' ? t('Week {n}', { n }) : t('Month {n}', { n })
  const cohortName = (day: string) => (g === 'month' ? formatMonth(day) : formatDay(day, 'medium'))
  const rows = [
    {
      key: 'all',
      name: t('All cohorts'),
      size: result.people,
      cells: result.average,
    },
    ...result.cohorts.map((c) => ({
      key: c.period,
      name: cohortName(c.period),
      size: c.size,
      cells: c.cells,
    })),
  ]
  return (
    <div
      aria-busy={busy || undefined}
      className="refetching overflow-x-auto border-t px-(--card-p) py-3"
    >
      <table className="w-full border-separate border-spacing-0.5 text-callout tabular-nums">
        <caption className="sr-only">
          {t('Retention by {unit} cohort', { unit: unitName(g) })}
        </caption>
        <thead>
          <tr className="text-caption text-fg-muted">
            <th scope="col" className="sticky left-0 bg-card pr-3 text-left font-normal">
              {g === 'week' ? t('Week of') : t('Cohort')}
            </th>
            <th scope="col" className="pr-3 text-right font-normal">
              {t('People')}
            </th>
            {periods.map((n) => (
              <th key={n} scope="col" className="min-w-14 text-right font-normal whitespace-nowrap">
                {head(n)}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => (
            <tr key={r.key} className={cn(i === 0 && 'font-medium')}>
              <th
                scope="row"
                className="sticky left-0 h-10 bg-card pr-3 text-left font-normal whitespace-nowrap text-fg"
              >
                {r.name}
              </th>
              <td className="pr-3 text-right">{formatCount(r.size)}</td>
              {periods.map((n) => {
                const c = r.cells.find((x) => x.period === n)
                if (!c)
                  return (
                    <td key={n} className="text-right text-fg-subtle">
                      <span aria-hidden="true">–</span>
                      <span className="sr-only">{t('Not started yet')}</span>
                    </td>
                  )
                const label =
                  i === 0
                    ? formatPercent(c.rate)
                    : t('{returned} of {size} came back ({rate})', {
                        returned: formatCount(c.returned),
                        size: formatCount(r.size),
                        rate: formatPercent(c.rate),
                      })
                const pct = shade(c.rate, max)
                return (
                  <td
                    key={n}
                    title={c.running ? `${label} ${t('(so far)')}` : label}
                    className={cn(
                      'rounded-xs px-1.5 text-right leading-tight forced-colors:border forced-colors:border-[CanvasText]',
                      c.running && 'text-fg-muted italic',
                    )}
                    style={
                      pct
                        ? {
                            background: `color-mix(in oklab, var(--series-1) ${pct}%, transparent)`,
                          }
                        : undefined
                    }
                  >
                    <span className="block">{formatPercent(c.rate)}</span>
                    <span className="block text-caption text-fg-muted">
                      {formatCount(c.returned)}
                      {c.running && <span className="sr-only"> {t('(so far)')}</span>}
                    </span>
                  </td>
                )
              })}
            </tr>
          ))}
        </tbody>
      </table>
      <p className="mt-3 text-caption text-fg-muted">
        {t(
          'All cohorts: average over the cohorts whose period has ended. Italic figures belong to a period that is still running.',
        )}
      </p>
    </div>
  )
}
