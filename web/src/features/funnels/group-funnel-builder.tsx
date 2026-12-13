import { useId, useRef, useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/input'
import { Select } from '@/components/ui/select'
import { ApiError, type Site } from '@/lib/api/client'
import { periods, ymd } from '@/lib/dates'
import { formatCount, formatPercent } from '@/lib/format'
import { lower, t, tr } from '@/lib/i18n'
import { useGoals } from '../goals/goals-api'
import { honestLabel, type SiteGroup } from '../sites/groups-api'
import { FunnelBars } from './funnel-bars'
import {
  BuilderFooter,
  EditorSheet,
  type EditorShell,
  StepRows,
  useDebounced,
  useValueOptions,
} from './funnel-builder'
import { unitWord } from './funnels-api'
import {
  fromRows,
  GROUP_WINDOWS,
  type GroupFunnel,
  type GroupFunnelStep,
  groupFunnelErrors,
  groupStepName,
  groupStepRule,
  groupZone,
  hasGroupErrors,
  newFunnelRows,
  nextRow,
  type StepKind,
  type StepRow,
  sameDayOnly,
  toFigures,
  toRows,
  useDeleteGroupFunnel,
  useGoalsOf,
  useGroupFunnelPreview,
  useSaveGroupFunnel,
  withSite,
} from './group-funnels-api'

/**
 * The cross-site funnel sheet: name, ordered steps on the group's sites (site, then any page, a path prefix or a
 * goal of that site), the time limit and a live preview over the last 30 days. Edit mode has Delete, no archive.
 */
export function GroupFunnelSheet({
  group,
  members,
  funnel,
  onClose,
  onSaved,
  onDeleted = onClose,
}: {
  group: SiteGroup
  /** The group's sites, by name. */
  members: Site[]
  funnel?: GroupFunnel
  onClose: () => void
  onSaved: (f: GroupFunnel, created: boolean) => void
  onDeleted?: () => void
}) {
  return (
    <EditorSheet onClose={onClose}>
      {(shell) => (
        <GroupBuilder
          group={group}
          members={members}
          funnel={funnel}
          shell={shell}
          onSaved={onSaved}
          onDeleted={onDeleted}
        />
      )}
    </EditorSheet>
  )
}

function GroupBuilder({
  group,
  members,
  funnel,
  shell,
  onSaved,
  onDeleted,
}: {
  group: SiteGroup
  members: Site[]
  funnel?: GroupFunnel
  shell: EditorShell
  onSaved: (f: GroupFunnel, created: boolean) => void
  onDeleted: () => void
}) {
  const id = useId()
  const save = useSaveGroupFunnel(group.id)
  const remove = useDeleteGroupFunnel(group.id)
  const memberIds = members.map((s) => s.id)
  const [initial] = useState(() => ({
    name: funnel?.name ?? '',
    steps: funnel ? toRows(funnel.steps) : newFunnelRows(memberIds),
    window_days: funnel?.window_days ?? 7,
  }))
  const [form, setForm] = useState(initial)
  const [submitted, setSubmitted] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const body = useRef<HTMLDivElement>(null)
  const plain = (f: typeof form) => JSON.stringify({ ...f, steps: fromRows(f.steps) })
  const dirty = plain(form) !== plain(initial)
  shell.dirtyRef.current = dirty
  const allErrors = groupFunnelErrors(form)
  const errors = submitted ? allErrors : { steps: [] as (string | undefined)[] }
  const server = save.error instanceof ApiError ? save.error : undefined
  const nameTaken = server?.status === 409
  const steps = fromRows(form.steps)

  const patch = (p: Partial<typeof form>) => {
    save.reset()
    setForm((f) => ({ ...f, ...p }))
  }
  const setStep = (i: number, next: StepRow) =>
    patch({ steps: form.steps.map((s, j) => (j === i ? next : s)) })

  function submitForm() {
    setSubmitted(true)
    if (save.isPending) return
    if (!dirty && funnel) return
    if (hasGroupErrors(allErrors)) {
      setTimeout(() => body.current?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus())
      return
    }
    save.mutate(
      { id: funnel?.id, name: form.name.trim(), steps, window_days: form.window_days },
      { onSuccess: (f) => onSaved(f, !funnel) },
    )
  }
  shell.submitRef.current = submitForm

  return (
    <div ref={body} className="contents">
      <DialogHeader>
        <DialogTitle>{funnel ? funnel.name : t('New funnel')}</DialogTitle>
        <DialogDescription>
          {t('Counts people across {name}.', { name: group.name })}
          <span className="block text-fg-muted">{honestLabel(group.sharing)}</span>
        </DialogDescription>
      </DialogHeader>
      {server && !nameTaken && <Banner tone="danger">{server.message}</Banner>}
      <Field
        label={t('Name')}
        error={
          errors.name ?? (nameTaken ? t('A funnel with this name already exists.') : undefined)
        }
      >
        <Input
          value={form.name}
          maxLength={100}
          autoComplete="off"
          placeholder={t('e.g. Blog to purchase')}
          onChange={(e) => patch({ name: e.target.value })}
        />
      </Field>

      <div className="flex flex-col gap-2">
        <h3 className="text-headline text-fg">{t('Steps')}</h3>
        <StepRows
          steps={form.steps}
          onChange={(steps) => patch({ steps })}
          newStep={(last) => nextRow(last, memberIds)}
          errors={errors.steps}
          renderFields={(s, i, errId) => ({
            head: (
              <Select
                aria-label={t('Step {i} site', { i: i + 1 })}
                value={String(s.site_id)}
                onValueChange={(v) => setStep(i, withSite(s, Number(v)))}
                options={members.map((m) => ({ value: String(m.id), label: m.name }))}
              />
            ),
            body: (
              <div className="flex min-w-0 flex-col gap-2 pl-8">
                <StepMatch
                  step={s}
                  i={i}
                  site={members.find((m) => m.id === s.site_id)}
                  errId={errId}
                  onChange={(next) => setStep(i, next)}
                />
                <Field label={t('Step label')}>
                  <Input
                    data-step={s.uid}
                    data-part="label"
                    value={s.label}
                    maxLength={100}
                    autoComplete="off"
                    placeholder={t('e.g. Read article')}
                    onChange={(e) => setStep(i, { ...s, label: e.target.value })}
                  />
                </Field>
              </div>
            ),
          })}
        />
      </div>

      <div className="flex flex-col gap-1.5">
        <label htmlFor={`${id}-window`} className="text-callout text-fg">
          {t('Time limit from first to last step')}
        </label>
        <Select
          id={`${id}-window`}
          value={String(form.window_days)}
          onValueChange={(v) => patch({ window_days: Number(v) })}
          options={GROUP_WINDOWS.map((w) => ({ value: String(w.value), label: w.label }))}
        />
        {sameDayOnly(group.sharing) && (
          <p className="text-callout text-fg-muted">
            {t('With cookieless sharing only, steps on different sites join only on the same day.')}
          </p>
        )}
      </div>

      {allErrors.steps.some(Boolean) ? (
        <p aria-live="polite" className="rounded-md bg-subtle p-3 text-callout text-fg-muted">
          {t('Complete the steps to see a preview.')}
        </p>
      ) : (
        <Preview group={group} members={members} steps={steps} windowDays={form.window_days} />
      )}

      <BuilderFooter
        shell={shell}
        deleting={
          deleting && funnel
            ? {
                name: funnel.name,
                pending: remove.isPending,
                onKeep: () => setDeleting(false),
                onDelete: () => remove.mutate(funnel.id, { onSuccess: onDeleted }),
              }
            : undefined
        }
        onDelete={funnel ? () => setDeleting(true) : undefined}
        saveLabel={funnel ? t('Save changes') : t('Create funnel')}
        saveDisabled={Boolean(funnel) && !dirty}
        saving={save.isPending}
        onSave={submitForm}
      />
    </div>
  )
}

/** Row 2 of a step: what it matches on its site (type select, then the path or the goal). */
function StepMatch({
  step: s,
  i,
  site,
  errId,
  onChange,
}: {
  step: StepRow
  i: number
  site?: Site
  errId?: string
  onChange: (next: StepRow) => void
}) {
  const goals = useGoals(s.site_id).data ?? []
  const invalid = errId ? true : undefined
  return (
    <div className="flex min-w-0 gap-2">
      <Select
        aria-label={t('Step {i} type', { i: i + 1 })}
        className={s.kind === 'any' ? undefined : 'w-44 shrink-0'}
        value={s.kind}
        onValueChange={(v) => onChange({ ...s, kind: v as StepKind })}
        options={[
          { value: 'any', label: t('Any page') },
          { value: 'path', label: t('Page starts with') },
          { value: 'goal', label: t('Goal'), disabled: goals.length === 0 },
        ]}
      />
      {s.kind === 'path' && site && (
        <PathInput step={s} i={i} site={site} errId={errId} onChange={onChange} />
      )}
      {s.kind === 'goal' && (
        <div className="min-w-0 flex-1">
          <Select
            aria-label={t('Step {i} goal', { i: i + 1 })}
            aria-invalid={invalid}
            aria-describedby={errId}
            value={s.goal_id ? String(s.goal_id) : undefined}
            placeholder={t('Choose a goal…')}
            onValueChange={(v) => onChange({ ...s, goal_id: Number(v) })}
            options={goals.map((g) => ({
              value: String(g.id),
              label: g.archived ? `${g.name} (archived)` : g.name,
            }))}
          />
        </div>
      )}
    </div>
  )
}

/** The path prefix with the site's top pages as suggestions (native datalist). */
function PathInput({
  step: s,
  i,
  site,
  errId,
  onChange,
}: {
  step: StepRow
  i: number
  site: Site
  errId?: string
  onChange: (next: StepRow) => void
}) {
  const id = useId()
  const pages = useValueOptions(site).pages
  return (
    <>
      <Input
        data-step={s.uid}
        data-part="value"
        aria-label={t('Step {n} {field}', { n: i + 1, field: lower(t('Path')) })}
        aria-invalid={errId ? true : undefined}
        aria-describedby={errId}
        value={s.path}
        maxLength={1024}
        autoComplete="off"
        spellCheck={false}
        list={`${id}-pages`}
        placeholder={t('e.g. {example}', { example: '/blog/' })}
        className="min-w-0 flex-1 font-mono placeholder:font-sans"
        onChange={(e) => onChange({ ...s, path: e.target.value })}
      />
      <datalist id={`${id}-pages`}>
        {pages.map((v) => (
          <option key={v} value={v} />
        ))}
      </datalist>
    </>
  )
}

/** "Would have converted in the last 30 days: 184 of 2,310 people who entered · 8.0 %" + compact bars. */
function Preview({
  group,
  members,
  steps,
  windowDays,
}: {
  group: SiteGroup
  members: Site[]
  steps: GroupFunnelStep[]
  windowDays: number
}) {
  const tz = groupZone(group, members)
  const key = useDebounced(JSON.stringify({ steps, window_days: windowDays }), 500)
  const period = periods(30, ymd(new Date(), tz)).current
  const q = useGroupFunnelPreview(group.id, { ...JSON.parse(key), ...period, timezone: tz })
  const goals = useGoalsOf(steps.map((s) => s.site_id))
  const names = {
    siteName: (id: number) => members.find((m) => m.id === id)?.name ?? `#${id}`,
    goalName: (id: number) => goals.get(id)?.name,
  }
  const r = q.data
  const f = r && toFigures(r)
  return (
    <section aria-label={t('Preview')} className="flex flex-col gap-2 rounded-md bg-subtle p-3">
      <p className="text-callout text-fg-muted">{t('Would have converted in the last 30 days')}</p>
      <p aria-live="polite" className="text-body text-fg tabular-nums">
        {q.isError ? (
          <span className="text-danger">{q.error.message}</span>
        ) : !f || q.isFetching ? (
          <span className="text-fg-muted">{t('Counting…')}</span>
        ) : (
          <>
            {tr('{span} of {entered} {unit} who entered', {
              span: <span className="text-title2">{formatCount(f.completed)}</span>,
              entered: formatCount(f.entered),
              unit: unitWord('people'),
            })}
            {f.entered > 0 && (
              <span className="text-callout text-fg-muted">
                {' '}
                · {formatPercent(f.completed / f.entered)}
              </span>
            )}
          </>
        )}
      </p>
      {r && f && !q.isError && (
        <div className={q.isFetching ? 'opacity-60' : undefined}>
          <FunnelBars
            result={f}
            unit="people"
            compact
            describe={(i) => {
              const s = r.steps[i] as GroupFunnelStep
              return { name: groupStepName(s, names), rule: groupStepRule(s, names) }
            }}
          />
        </div>
      )}
    </section>
  )
}
