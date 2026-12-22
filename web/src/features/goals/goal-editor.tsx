import { type RefObject, useId, useRef, useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Field, Input, Label } from '@/components/ui/input'
import { PreviewBox } from '@/components/ui/preview-box'
import { Select } from '@/components/ui/select'
import { ApiError, type QueryResult, type Site, toRecords, useStats } from '@/lib/api/client'
import { dayKey, eachDay, type Period, periods, ymd } from '@/lib/dates'
import { formatCount, formatPercent, formatRatio } from '@/lib/format'
import { t } from '@/lib/i18n'
import { currentLocale } from '@/lib/locale'
import { useDebounced } from '@/lib/use-debounced'
import { usePropKeys } from '../tracking/tracking-api'
import {
  type Goal,
  goalCommand,
  goalErrors,
  goalFilters,
  isVisitGoal,
  MATCH_TYPES,
  type MatchType,
  useDeleteGoal,
  useSaveGoal,
} from './goals-api'
import { formatMoney } from './goals-report'
import {
  cleanConditions,
  conditionsError,
  type PropCondition,
  PropConditions,
} from './prop-conditions'

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)

const last30 = (tz: string): Period => periods(30, ymd(new Date(), tz)).current

interface Form {
  name: string
  match_type: MatchType
  match_value: string
  value: string
  conditions: PropCondition[]
  value_mode: 'fixed' | 'event'
}

const formOf = (g?: Goal): Form => ({
  name: g?.name ?? '',
  match_type: g?.match_type ?? 'path_equals',
  match_value: g?.match_value ?? '',
  value: g?.value ? String(g.value) : '',
  conditions: g?.conditions ?? [],
  value_mode: g?.value_mode ?? 'fixed',
})

/** "€" for EUR: the amount 0 formatted in the site currency, without its digits and separators. */
const currencySymbol = (currency: string) =>
  formatMoney(0, currency).replace(/[\d\s.,]/g, '') || currency

/** The sheet body (settings.md §5.1, §5.4): fields, live preview, archive row, footer. */
export function GoalEditor({
  site,
  goal,
  confirm,
  onKeep,
  onDiscard,
  dirtyRef,
  submitRef,
  onCancel,
  onSaved,
  onArchived,
  onDeleted,
}: {
  site: Site
  goal?: Goal
  confirm: boolean
  onKeep: () => void
  onDiscard: () => void
  dirtyRef: RefObject<boolean>
  submitRef: RefObject<() => void>
  onCancel: () => void
  onSaved: (g: Goal, created: boolean) => void
  onArchived: (g: Goal, undo: () => void) => void
  onDeleted: (g: Goal) => void
}) {
  const id = useId()
  const save = useSaveGoal(site.id)
  const remove = useDeleteGoal(site.id)
  const [deleting, setDeleting] = useState(false)
  const initial = formOf(goal)
  const [form, setForm] = useState(initial)
  const [submitted, setSubmitted] = useState(false)
  const dirty = JSON.stringify(form) !== JSON.stringify(initial)
  dirtyRef.current = dirty
  const isEvent = form.match_type === 'event_name'
  const condError = isEvent ? conditionsError(form.conditions) : undefined
  const allErrors = { ...goalErrors(form), ...(condError ? { conditions: condError } : {}) }
  const errors: Partial<Record<keyof typeof allErrors, string>> = submitted ? allErrors : {}
  const eventName = useDebounced(isEvent ? form.match_value.trim() : '', 400)
  const propKeys = usePropKeys(eventName ? site.id : undefined, eventName).data ?? []
  const server = save.error instanceof ApiError ? save.error : undefined
  const nameTaken = server?.status === 409
  const type = MATCH_TYPES.find((m) => m.value === form.match_type) ?? MATCH_TYPES[0]
  const set = (patch: Partial<Form>) => {
    save.reset()
    setForm((f) => ({ ...f, ...patch }))
  }
  const body = useRef<HTMLDivElement>(null)

  function submit() {
    setSubmitted(true)
    if (save.isPending) return
    if (!dirty && goal) return
    if (Object.keys(allErrors).length > 0) {
      setTimeout(() => body.current?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus())
      return
    }
    const value = form.value.trim() ? Number(form.value.replace(',', '.')) : 0
    save.mutate(
      {
        id: goal?.id,
        name: form.name.trim(),
        match_type: form.match_type,
        match_value: form.match_value.trim(),
        // 0 removes a value on update; on create an omitted value means none.
        ...(value || goal ? { value } : {}),
        // Event-only settings; changing to another type drops them on the server.
        ...(isEvent
          ? { conditions: cleanConditions(form.conditions), value_mode: form.value_mode }
          : {}),
      },
      { onSuccess: (g) => onSaved(g, !goal) },
    )
  }
  submitRef.current = submit

  function archive() {
    if (!goal) return
    const to = !goal.archived
    save.mutate(
      { id: goal.id, archived: to },
      { onSuccess: (g) => onArchived(g, () => save.mutate({ id: g.id, archived: !to })) },
    )
  }

  const matchError = errors.match_value
  const manual = form.match_type === 'manual'
  const matchHelp =
    {
      event_name: t('The name sent with the event, case-sensitive.'),
      path_matches: t('* stands for any characters, e.g. {example}. Case-sensitive.', {
        example: '/blog/*/comments',
      }),

      visit_duration: t('Seconds from the first to the last action of the visit.'),
      pages_per_visit: t('Counted at the visit’s pageview of that number.'),
      manual: goal
        ? t(
            'Call it on your website or in your app; {command} also sends revenue. Matomo’s {trackGoal} counts too.',
            {
              command: goalCommand(goal.id).replace(')', ', 9.9)'),
              trackGoal: `trackGoal(${goal.id})`,
            },
          )
        : t('The command shows the goal’s id once the goal is created.'),
    }[form.match_type as string] ??
    t('Without domain or query string, e.g. {example}. Case-sensitive.', { example: type?.example })
  // The live preview filters visits; visit goals have no such filter, a manual goal one only once it has an id.
  const preview = manual
    ? goal && { type: 'event_name' as MatchType, value: `goal:${goal.id}`, conditions: [] }
    : !isVisitGoal(form.match_type) &&
      form.match_type !== 'path_matches' && {
        type: form.match_type,
        value: form.match_value.trim(),
        conditions: isEvent ? cleanConditions(form.conditions) : [],
      }
  const showPreview =
    !allErrors.match_value && !condError && Boolean(site.first_event_at) && Boolean(preview)
  const created = goal
    ? new Intl.DateTimeFormat(currentLocale().locale, { dateStyle: 'medium' }).format(
        new Date(goal.created_at),
      )
    : undefined

  return (
    <div ref={body} className="contents">
      <DialogHeader>
        <DialogTitle>{goal ? goal.name : t('New goal')}</DialogTitle>
        <DialogDescription>
          {created ? t('Created {created} · ', { created }) : ''}
          {t('Counts visits, not events.')}
        </DialogDescription>
      </DialogHeader>
      {server && !nameTaken && <Banner tone="danger">{server.message}</Banner>}
      {remove.error && <Banner tone="danger">{remove.error.message}</Banner>}
      <Field
        label={t('Name')}
        error={errors.name ?? (nameTaken ? t('A goal with this name already exists.') : undefined)}
      >
        <Input
          value={form.name}
          maxLength={100}
          autoComplete="off"
          placeholder={t('e.g. Signed up')}
          onChange={(e) => set({ name: e.target.value })}
        />
      </Field>
      <fieldset className="flex min-w-0 flex-col gap-1.5">
        <legend className="mb-1.5 text-headline text-fg">{t('Counts a visit when')}</legend>
        <div className="grid grid-cols-[minmax(0,11rem)_minmax(0,1fr)] gap-2 max-sm:grid-cols-1">
          <Select
            aria-label={t('Match type')}
            value={form.match_type}
            onValueChange={(v) => set({ match_type: v as MatchType })}
            options={MATCH_TYPES.map((m) => ({ value: m.value, label: m.label }))}
          />
          {manual ? (
            // The command to copy (read-only): the goal's id is all a manual goal matches.
            <Input
              aria-label={t('Tracker command')}
              aria-describedby={`${id}-match`}
              readOnly
              value={goalCommand(goal?.id)}
              className="font-mono text-fg-muted"
              onFocus={(e) => e.currentTarget.select()}
            />
          ) : (
            <Input
              aria-label={type?.field ?? t('Value')}
              aria-invalid={matchError ? true : undefined}
              aria-describedby={`${id}-match`}
              value={form.match_value}
              maxLength={512}
              inputMode={isVisitGoal(form.match_type) ? 'numeric' : undefined}
              autoComplete="off"
              spellCheck={false}
              // v3 §2.10: sans "e.g." placeholders; mono only for the entered value.
              placeholder={type?.example && t('e.g. {example}', { example: type.example })}
              className={form.match_value ? 'font-mono' : undefined}
              onChange={(e) => set({ match_value: e.target.value })}
            />
          )}
        </div>
        <p
          id={`${id}-match`}
          role={matchError ? 'alert' : undefined}
          className={matchError ? 'text-callout text-danger' : 'text-callout text-fg-muted'}
        >
          {matchError ?? matchHelp}
        </p>
        {isEvent && (
          <PropConditions
            label={t('Property conditions')}
            conditions={form.conditions}
            onChange={(conditions) => set({ conditions })}
            keys={propKeys}
            error={errors.conditions}
          />
        )}
      </fieldset>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${id}-value`}>{t('Value per conversion')}</Label>
        <div className="flex flex-wrap gap-2">
          {isEvent && (
            <Select
              aria-label={t('Value source')}
              className="w-44"
              value={form.value_mode}
              onValueChange={(v) => set({ value_mode: v as Form['value_mode'] })}
              options={[
                { value: 'fixed', label: t('Fixed amount') },
                { value: 'event', label: t('The event’s value') },
              ]}
            />
          )}
          <div className="relative w-40">
            <span
              aria-hidden="true"
              className="pointer-events-none absolute top-1/2 left-2.5 -translate-y-1/2 text-body text-fg-muted"
            >
              {currencySymbol(site.currency)}
            </span>
            <Input
              id={`${id}-value`}
              value={form.value}
              inputMode="decimal"
              autoComplete="off"
              // m10: the example follows the region (en-DE "9,90").
              placeholder={t('e.g. {example}', { example: formatRatio(9.9) })}
              aria-invalid={errors.value ? true : undefined}
              aria-describedby={`${id}-value-help`}
              className="pl-8 tabular-nums"
              onChange={(e) => set({ value: e.target.value })}
            />
          </div>
        </div>
        <p
          id={`${id}-value-help`}
          role={errors.value ? 'alert' : undefined}
          className={errors.value ? 'text-callout text-danger' : 'text-callout text-fg-muted'}
        >
          {errors.value ??
            (manual
              ? t('Optional, in {currency}. Used when the command sends no revenue.', {
                  currency: site.currency,
                })
              : isEvent && form.value_mode === 'event'
                ? t(
                    'Revenue is the value sent with the event, e.g. {example}; the amount here counts when none is sent.',
                    { example: "adnek('event', 'purchase', { value: 49 })" },
                  )
                : t('Optional, in {currency}. Revenue in reports = conversions × value.', {
                    currency: site.currency,
                  }))}
        </p>
      </div>
      {showPreview && preview && (
        <Preview
          site={site}
          type={preview.type}
          value={preview.value}
          conditions={preview.conditions}
        />
      )}
      {goal && (
        <div className="mt-auto flex flex-wrap items-center justify-between gap-3 border-t pt-4">
          <p className="text-callout text-fg-muted">
            {dirty
              ? t('Save or discard your changes first.')
              : goal.archived
                ? t('Restoring counts it in reports again.')
                : t('Archiving hides it from reports; history is kept.')}
          </p>
          <span className="flex gap-2">
            <Button aria-disabled={dirty || undefined} onClick={() => !dirty && archive()}>
              {goal.archived ? t('Restore goal') : t('Archive goal')}
            </Button>
            {/* m9: only an archived goal can be deleted; archiving first keeps mistakes cheap. */}
            {goal.archived && (
              <Button className="text-danger" onClick={() => setDeleting(true)}>
                {t('Delete…')}
              </Button>
            )}
          </span>
        </div>
      )}
      <DialogFooter className="justify-between">
        {deleting && goal ? (
          <>
            <p role="status" className="text-callout text-fg">
              {t("Delete {name}? Its conversions leave every report. This can't be undone.", {
                name: goal.name,
              })}
            </p>
            <span className="flex gap-3">
              <Button autoFocus onClick={() => setDeleting(false)}>
                {t('Cancel')}
              </Button>
              <Button
                variant="danger"
                loading={remove.isPending}
                onClick={() => remove.mutate(goal.id, { onSuccess: () => onDeleted(goal) })}
              >
                {t('Delete goal')}
              </Button>
            </span>
          </>
        ) : confirm ? (
          <>
            <p role="status" className="text-callout text-fg">
              {t('Discard changes?')}
            </p>
            <span className="flex gap-3">
              <Button autoFocus onClick={onKeep}>
                {t('Keep editing')}
              </Button>
              <Button variant="danger" onClick={onDiscard}>
                {t('Discard')}
              </Button>
            </span>
          </>
        ) : (
          <>
            <p className="text-caption text-fg-subtle pointer-coarse:invisible">
              {isMac ? '⌘S' : t('Ctrl S')} {t('saves')}
            </p>
            <span className="flex gap-3">
              <Button onClick={onCancel}>{t('Cancel')}</Button>
              <Button
                variant="primary"
                disabled={Boolean(goal) && !dirty}
                loading={save.isPending}
                aria-keyshortcuts="Control+S Meta+S"
                onClick={submit}
              >
                {goal ? t('Save changes') : t('Create goal')}
              </Button>
            </span>
          </>
        )}
      </DialogFooter>
    </div>
  )
}

/** "Would have matched 184 visits in the last 30 days · 0.8 % of 23,040" + the daily line. */
function Preview({
  site,
  type,
  value,
  conditions,
}: {
  site: Site
  type: MatchType
  value: string
  conditions: PropCondition[]
}) {
  const tz = site.timezone || 'UTC'
  const rule = useDebounced(JSON.stringify({ type, value, conditions }), 400)
  const {
    type: item,
    value: v,
    conditions: cs,
  } = JSON.parse(rule) as {
    type: MatchType
    value: string
    conditions: PropCondition[]
  }
  const period = last30(tz)
  const base = { site_ids: [site.id], timezone: tz, ...period }
  const filters = v ? goalFilters(item, v, cs) : undefined
  const matched = useStats(
    filters
      ? {
          ...base,
          metrics: ['visits'],
          interval: 'day',
          totals: true,
          filters,
        }
      : undefined,
  )

  const all = useStats({ ...base, metrics: ['visits'] })
  const series = matched.data ? dailyVisits(matched.data, eachDay(period), tz) : undefined
  const n = series === undefined ? undefined : Number(matched.data?.totals?.visits ?? sum(series))
  const total = Number(all.data?.rows?.[0]?.[0] ?? 0)
  return (
    <PreviewBox
      title={t('Would have matched in the last 30 days')}
      counting={n === undefined || matched.isFetching}
      error={matched.isError}
      onRetry={() => void matched.refetch()}
      below={series && series.length > 1 && <Line values={series} />}
    >
      <span className="text-title2">{t('{count} visits', { count: n ?? 0 })}</span>
      {n !== undefined && total > 0 && (
        <span className="text-callout text-fg-muted">
          {' '}
          {t('· {percent} of {total}', {
            percent: formatPercent(n / total),
            total: formatCount(total),
          })}
        </span>
      )}
    </PreviewBox>
  )
}

const sum = (xs: number[]) => xs.reduce((a, b) => a + b, 0)

/** Daily `visits` of a result, zero-filled. */
function dailyVisits(d: QueryResult, days: string[], tz: string): number[] {
  const byDay = new Map(toRecords(d).map((r) => [dayKey(r.date, tz), Number(r.visits ?? 0)]))
  return days.map((day) => byDay.get(day) ?? 0)
}

/** A 2 px teal line of a daily series, full width (decorative; the number carries the meaning). */
function Line({ values }: { values: number[] }) {
  const max = Math.max(...values) || 1
  const pts = values
    .map((v, i) => `${(i / (values.length - 1)) * 100},${22 - (v / max) * 20}`)
    .join(' ')
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 100 24"
      preserveAspectRatio="none"
      className="mt-1 h-6 w-full overflow-visible"
    >
      <polyline
        points={pts}
        fill="none"
        stroke="var(--series-1)"
        strokeWidth={2}
        strokeLinejoin="round"
        vectorEffect="non-scaling-stroke"
      />
    </svg>
  )
}
