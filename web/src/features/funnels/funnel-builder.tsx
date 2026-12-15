import { ArrowDown, ArrowUp, Plus, X } from 'lucide-react'
import {
  type KeyboardEvent,
  type ReactNode,
  type RefObject,
  useEffect,
  useId,
  useRef,
  useState,
} from 'react'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import {
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Sheet,
  SheetContent,
} from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/input'
import { Select } from '@/components/ui/select'
import { honestLabel, useOrgDetail } from '@/features/privacy/cross-site-api'
import { ApiError, type Site, toRecords, useSites, useStats } from '@/lib/api/client'
import { periods, ymd } from '@/lib/dates'
import { formatCount, formatPercent } from '@/lib/format'
import { lower, t, tr } from '@/lib/i18n'
import { useGoals } from '../goals/goals-api'
import { cleanConditions, type PropCondition, PropConditions } from '../goals/prop-conditions'
import { usePropKeys } from '../tracking/tracking-api'
import { FunnelBars } from './funnel-bars'
import {
  type Definition,
  type Funnel,
  type FunnelStep,
  funnelErrors,
  hasErrors,
  MAX_STEPS,
  MIN_STEPS,
  moveStep,
  STEP_TYPES,
  type StepType,
  spansSites,
  unitWord,
  useDeleteFunnel,
  useFunnelPreview,
  useGoalsOf,
  useSaveFunnel,
  useSiteName,
  WINDOWS,
} from './funnels-api'

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)

/** What the builder edits: a saved funnel, or a new one (optionally from a template). */
export type BuilderTarget =
  | { funnel: Funnel }
  | { template?: { name: string; steps: FunnelStep[] } }

type Row = FunnelStep & { uid: number }
let uid = 0
/** A fresh key for a step row (stable across moves). */
export const nextUid = () => ++uid
const rows = (steps: FunnelStep[]): Row[] =>
  steps.map((s) => ({ ...s, label: s.label ?? '', uid: nextUid() }))
const blank = (): FunnelStep => ({ type: 'path_equals', value: '', label: '' })

/** What a builder inside EditorSheet gets: the dirty and submit refs and the inline discard question. */
export type EditorShell = {
  dirtyRef: RefObject<boolean>
  submitRef: RefObject<() => void>
  confirm: boolean
  onKeep: () => void
  onCancel: () => void
  onDiscard: () => void
}

/**
 * The sheet of the funnel builders: Ctrl/⌘ S submits, a dirty close asks inline (the footer's
 * "Discard changes?").
 */
export function EditorSheet({
  onClose,
  children,
}: {
  onClose: () => void
  children: (shell: EditorShell) => ReactNode
}) {
  const dirty = useRef(false)
  const submit = useRef<() => void>(() => {})
  const [confirm, setConfirm] = useState(false)
  const close = () => (dirty.current ? setConfirm(true) : onClose())
  return (
    <Sheet open onOpenChange={(o) => !o && close()}>
      <SheetContent
        onKeyDown={(e) => {
          if (e.key.toLowerCase() === 's' && (e.metaKey || e.ctrlKey) && !e.altKey) {
            e.preventDefault()
            submit.current()
          }
        }}
      >
        {children({
          dirtyRef: dirty,
          submitRef: submit,
          confirm,
          onKeep: () => setConfirm(false),
          onCancel: close,
          onDiscard: onClose,
        })}
      </SheetContent>
    </Sheet>
  )
}

/**
 * The funnel sheet: name, ordered steps (add, remove, reorder with
 * buttons or Alt+↑/↓), options and a live preview over the last 30 days. Dirty close asks inline.
 */
export function FunnelSheet({
  site,
  target,
  onClose,
  onSaved,
  onDeleted = onClose,
}: {
  site: Site
  target: BuilderTarget
  onClose: () => void
  onSaved: (f: Funnel, created: boolean) => void
  onDeleted?: () => void
}) {
  return (
    <EditorSheet onClose={onClose}>
      {(shell) => (
        <Builder
          site={site}
          target={target}
          shell={shell}
          onDeleted={onDeleted}
          onSaved={onSaved}
        />
      )}
    </EditorSheet>
  )
}

/**
 * The ordered step cards of a builder: number badge, `head` (the step's main select), ↑ ↓ ✕, then `body`; Alt+↑/↓
 * moves a step, every move and removal is announced and focus follows the row. Add step appends `newStep(last)`.
 */
export function StepRows<T extends { uid: number }>({
  steps,
  onChange,
  newStep,
  errors = [],
  renderFields,
}: {
  steps: T[]
  onChange: (steps: T[]) => void
  newStep: (last: T | undefined) => T
  /** Error of each step (shown under its card, `role="alert"`). */
  errors?: (string | undefined)[]
  /** The card's content; `errId` is the id of the step's error for `aria-describedby`. */
  renderFields: (s: T, i: number, errId: string | undefined) => { head: ReactNode; body: ReactNode }
}) {
  const id = useId()
  const list = useRef<HTMLDivElement>(null)
  const [announce, setAnnounce] = useState('')
  // After a move or removal, focus the same control of the moved step (or the next step).
  const focusNext = useRef<{ uid: number; part: string } | null>(null)
  useEffect(() => {
    const f = focusNext.current
    if (!f) return
    focusNext.current = null
    const root = list.current
    const el =
      root?.querySelector<HTMLElement>(`[data-step="${f.uid}"][data-part="${f.part}"]`) ??
      root?.querySelector<HTMLElement>(`[data-row="${f.uid}"] button, [data-row="${f.uid}"] input`)
    el?.focus()
  })
  function move(i: number, to: number, part: string) {
    if (to < 0 || to >= steps.length) return
    const s = steps[i] as T
    focusNext.current = { uid: s.uid, part }
    onChange(moveStep(steps, i, to))
    setAnnounce(t('Step {i} moved to position {to}.', { i: i + 1, to: to + 1 }))
  }
  function removeStep(i: number) {
    if (steps.length <= MIN_STEPS) return
    const next = steps[i + 1] ?? steps[i - 1]
    focusNext.current = next ? { uid: next.uid, part: 'value' } : null
    onChange(steps.filter((_, j) => j !== i))
    setAnnounce(t('Step {i} removed.', { i: i + 1 }))
  }
  function addStep() {
    if (steps.length >= MAX_STEPS) return
    const s = newStep(steps[steps.length - 1])
    focusNext.current = { uid: s.uid, part: 'value' }
    onChange([...steps, s])
  }
  function onStepKey(e: KeyboardEvent, i: number) {
    if (!e.altKey || (e.key !== 'ArrowUp' && e.key !== 'ArrowDown')) return
    e.preventDefault()
    const part = (e.target as HTMLElement).dataset.part ?? 'type'
    move(i, e.key === 'ArrowUp' ? i - 1 : i + 1, part)
  }
  const n = steps.length
  return (
    <div ref={list} className="flex flex-col gap-2">
      <p aria-live="polite" className="sr-only">
        {announce}
      </p>
      <ol className="flex flex-col gap-2">
        {steps.map((s, i) => {
          const err = errors[i]
          const errId = err ? `${id}-step-${s.uid}-err` : undefined
          const { head, body } = renderFields(s, i, errId)
          return (
            <li key={s.uid} data-row={s.uid}>
              <fieldset
                className="flex min-w-0 flex-col gap-2 rounded-md border p-3"
                onKeyDown={(e) => onStepKey(e, i)}
              >
                <legend className="sr-only">
                  {t('Step')} {i + 1}
                </legend>
                <div className="flex items-center gap-2">
                  <span
                    aria-hidden="true"
                    className="inline-flex size-6 shrink-0 items-center justify-center rounded-full bg-muted text-caption font-semibold text-fg tabular-nums"
                  >
                    {i + 1}
                  </span>
                  <div className="min-w-0 flex-1">{head}</div>
                  <span className="flex shrink-0">
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      data-step={s.uid}
                      data-part="up"
                      aria-label={t('Move step {i} up', { i: i + 1 })}
                      aria-disabled={i === 0 || undefined}
                      aria-keyshortcuts="Alt+ArrowUp"
                      onClick={() => move(i, i - 1, 'up')}
                    >
                      <ArrowUp aria-hidden="true" />
                    </Button>
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      data-step={s.uid}
                      data-part="down"
                      aria-label={t('Move step {i} down', { i: i + 1 })}
                      aria-disabled={i === n - 1 || undefined}
                      aria-keyshortcuts="Alt+ArrowDown"
                      onClick={() => move(i, i + 1, 'down')}
                    >
                      <ArrowDown aria-hidden="true" />
                    </Button>
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      data-step={s.uid}
                      data-part="remove"
                      aria-label={t('Remove step {i}', { i: i + 1 })}
                      aria-disabled={n <= MIN_STEPS || undefined}
                      onClick={() => removeStep(i)}
                    >
                      <X aria-hidden="true" />
                    </Button>
                  </span>
                </div>
                {body}
                {err && (
                  <p id={errId} role="alert" className="text-callout text-danger">
                    {err}
                  </p>
                )}
              </fieldset>
            </li>
          )
        })}
      </ol>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <Button aria-disabled={n >= MAX_STEPS || undefined} onClick={addStep}>
          <Plus aria-hidden="true" />
          {t('Add step')}
        </Button>
        <p className="text-caption text-fg-subtle pointer-coarse:hidden">
          {t('Alt ↑ / Alt ↓ moves a step')}
        </p>
      </div>
    </div>
  )
}

/**
 * The builders' footer: "⌘S saves", Cancel and the save button; inline "Discard changes?" while closing dirty and
 * inline "Delete {name}?" while deleting.
 */
export function BuilderFooter({
  shell,
  deleting,
  saveLabel,
  saveDisabled,
  saving,
  onSave,
}: {
  shell: Pick<EditorShell, 'confirm' | 'onKeep' | 'onCancel' | 'onDiscard'>
  deleting?: { name: string; pending: boolean; onKeep: () => void; onDelete: () => void }
  saveLabel: string
  saveDisabled: boolean
  saving: boolean
  onSave: () => void
}) {
  return (
    <DialogFooter className="justify-between">
      {deleting ? (
        <>
          <p role="status" className="text-callout text-fg">
            {t('Delete {name}?', { name: deleting.name })}
          </p>
          <span className="flex gap-3">
            <Button autoFocus onClick={deleting.onKeep}>
              {t('Cancel')}
            </Button>
            <Button variant="danger" loading={deleting.pending} onClick={deleting.onDelete}>
              {t('Delete funnel')}
            </Button>
          </span>
        </>
      ) : shell.confirm ? (
        <>
          <p role="status" className="text-callout text-fg">
            {t('Discard changes?')}
          </p>
          <span className="flex gap-3">
            <Button autoFocus onClick={shell.onKeep}>
              {t('Keep editing')}
            </Button>
            <Button variant="danger" onClick={shell.onDiscard}>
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
            <Button onClick={shell.onCancel}>{t('Cancel')}</Button>
            <Button
              variant="primary"
              disabled={saveDisabled}
              loading={saving}
              aria-keyshortcuts="Control+S Meta+S"
              onClick={onSave}
            >
              {saveLabel}
            </Button>
          </span>
        </>
      )}
    </DialogFooter>
  )
}

function Builder({
  site,
  target,
  shell,
  onDeleted,
  onSaved,
}: {
  site: Site
  target: BuilderTarget
  shell: EditorShell
  onDeleted: () => void
  onSaved: (f: Funnel, created: boolean) => void
}) {
  const id = useId()
  const funnel = 'funnel' in target ? target.funnel : undefined
  const template = 'template' in target ? target.template : undefined
  const save = useSaveFunnel(site.id)
  const remove = useDeleteFunnel(site.id)
  // A group's steps can each name a member (else: any member); goals belong to the members.
  const group = site.kind === 'group'
  const members = (useSites().data ?? []).filter((s) => site.site_ids?.includes(s.id))
  const own = useGoals(group ? undefined : site.id).data ?? []
  const memberGoals = useGoalsOf(group ? (site.site_ids ?? []) : [])
  // On a group a goal step names its website or app (the API requires it): goals of that one only.
  const goalsOf = (siteId?: number) =>
    group ? [...memberGoals.values()].filter((g) => g.site_id === siteId) : own
  const sharing = useOrgDetail(group ? site.org_id : undefined).data?.cross_site_visitors
  const [initial] = useState(() => ({
    name: funnel?.name ?? template?.name ?? '',
    steps: rows(funnel?.steps ?? template?.steps ?? [blank(), blank()]),
    window_seconds: funnel?.window_seconds ?? 0,
    mode: funnel?.mode ?? 'same_visit',
    strict_order: funnel?.strict_order ?? false,
  }))
  const [form, setForm] = useState(initial)
  const [submitted, setSubmitted] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const body = useRef<HTMLDivElement>(null)
  const plain = (f: typeof form) =>
    JSON.stringify({ ...f, steps: f.steps.map(({ uid: _, ...s }) => s) })
  const dirty = plain(form) !== plain(initial)
  shell.dirtyRef.current = dirty
  const steps: FunnelStep[] = form.steps.map(({ uid: _, ...s }) => ({
    ...(s.site_id ? { site_id: s.site_id } : {}),
    type: s.type,
    value: s.value.trim(),
    ...(s.label?.trim() ? { label: s.label.trim() } : {}),
    ...(s.type === 'event_name' && s.conditions?.length
      ? { conditions: cleanConditions(s.conditions) }
      : {}),
  }))
  const allErrors = funnelErrors({ name: form.name, steps: form.steps })
  const errors = submitted ? allErrors : { steps: [] as (string | undefined)[] }
  const server = save.error instanceof ApiError ? save.error : undefined
  const nameTaken = server?.status === 409
  const def: Definition = {
    steps,
    window_seconds: form.window_seconds,
    mode: form.mode,
    strict_order: form.strict_order,
  }
  const across = form.mode === 'across_visits'

  const patch = (p: Partial<typeof form>) => {
    save.reset()
    setForm((f) => ({ ...f, ...p }))
  }
  const setStep = (i: number, p: Partial<FunnelStep>) =>
    patch({ steps: form.steps.map((s, j) => (j === i ? { ...s, ...p } : s)) })
  // Steps on two websites or apps join only across visits: switch to it rather than fail on save.
  const span = spansSites(steps)
  function setSite(i: number, siteId: number | undefined) {
    const next = form.steps.map((s, j) =>
      j !== i
        ? s
        : s.type === 'goal_id'
          ? // A goal belongs to one website or app: a new choice clears it (Any has no goals).
            { ...s, site_id: siteId, type: siteId ? s.type : ('path_equals' as const), value: '' }
          : { ...s, site_id: siteId },
    )
    const spans = spansSites(next)
    patch({
      steps: next,
      ...(spans && !across
        ? { mode: 'across_visits' as const, window_seconds: form.window_seconds || 86400 }
        : {}),
    })
  }

  function submitForm() {
    setSubmitted(true)
    if (save.isPending) return
    if (!dirty && funnel) return
    if (hasErrors(allErrors)) {
      setTimeout(() => body.current?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus())
      return
    }
    save.mutate(
      {
        id: funnel?.id,
        name: form.name.trim(),
        ...def,
        window_seconds: across && !form.window_seconds ? 86400 : form.window_seconds,
      },
      { onSuccess: (f) => onSaved(f, !funnel) },
    )
  }
  shell.submitRef.current = submitForm

  const valueOptions = useValueOptions(site)
  const created = funnel
    ? new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' }).format(
        new Date(funnel.created_at),
      )
    : undefined

  return (
    <div ref={body} className="contents">
      <DialogHeader>
        <DialogTitle>{funnel ? funnel.name : t('New funnel')}</DialogTitle>
        <DialogDescription>
          {created ? t('Created {created} · ', { created }) : ''}
          {t('Counts')} {across ? t('visitors') : t('visits')}
          {t(', for all your history.')}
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
          placeholder={t('e.g. Signup path')}
          onChange={(e) => patch({ name: e.target.value })}
        />
      </Field>

      <div className="flex flex-col gap-2">
        <h3 className="text-headline text-fg">{t('Steps')}</h3>
        <StepRows
          steps={form.steps}
          onChange={(steps) => patch({ steps })}
          newStep={(last) => ({
            ...blank(),
            ...(last?.site_id ? { site_id: last.site_id } : {}),
            uid: nextUid(),
          })}
          errors={errors.steps}
          renderFields={(s, i, errId) => {
            const item = STEP_TYPES.find((x) => x.value === s.type) ?? STEP_TYPES[0]
            const goals = goalsOf(s.site_id)
            const type = (
              <Select
                aria-label={t('Step {i} type', { i: i + 1 })}
                value={s.type}
                onValueChange={(v) =>
                  setStep(i, { type: v as StepType, value: v === 'goal_id' ? '' : s.value })
                }
                options={STEP_TYPES.map((x) => ({
                  value: x.value,
                  label: x.label,
                  disabled: x.value === 'goal_id' && goals.length === 0,
                }))}
              />
            )
            return {
              // On a group the step's website or app comes first, then what it matches there.
              head: group ? (
                <Select
                  aria-label={t('Step {i} website or app', { i: i + 1 })}
                  value={s.site_id ? String(s.site_id) : 'any'}
                  onValueChange={(v) => setSite(i, v === 'any' ? undefined : Number(v))}
                  options={[
                    { value: 'any', label: t('Any website or app') },
                    ...members.map((m) => ({ value: String(m.id), label: m.name })),
                  ]}
                />
              ) : (
                type
              ),
              body: (
                <>
                  {group && type}
                  {s.type === 'goal_id' ? (
                    <Select
                      aria-label={t('Step {i} goal', { i: i + 1 })}
                      aria-invalid={errId ? true : undefined}
                      aria-describedby={errId}
                      value={s.value || undefined}
                      placeholder={t('Choose a goal…')}
                      onValueChange={(v) => setStep(i, { value: v })}
                      options={goals.map((g) => ({
                        value: String(g.id),
                        label: g.archived ? `${g.name} (archived)` : g.name,
                      }))}
                    />
                  ) : (
                    <Input
                      data-step={s.uid}
                      data-part="value"
                      aria-label={t('Step {n} {field}', {
                        n: i + 1,
                        field: lower(item?.field ?? ''),
                      })}
                      aria-invalid={errId ? true : undefined}
                      aria-describedby={errId}
                      value={s.value}
                      maxLength={512}
                      autoComplete="off"
                      spellCheck={false}
                      list={s.type === 'event_name' ? `${id}-events` : `${id}-pages`}
                      // §2.10: sans "e.g." placeholder; mono only for entered values.
                      placeholder={t('e.g. {example}', {
                        example:
                          s.type === 'event_name'
                            ? (item?.example ?? '')
                            : (['/blog', '/signup'][i] ?? item?.example ?? ''),
                      })}
                      className="font-mono placeholder:font-sans"
                      onChange={(e) => setStep(i, { value: e.target.value })}
                    />
                  )}
                  {s.type === 'event_name' && (
                    <StepConditions
                      site={site}
                      step={i + 1}
                      event={s.value.trim()}
                      conditions={s.conditions ?? []}
                      onChange={(conditions) => setStep(i, { conditions })}
                    />
                  )}
                  <Field label={t('Step label')}>
                    <Input
                      data-step={s.uid}
                      data-part="label"
                      value={s.label ?? ''}
                      maxLength={100}
                      autoComplete="off"
                      placeholder={t('e.g. Viewed pricing')}
                      onChange={(e) => setStep(i, { label: e.target.value })}
                    />
                  </Field>
                </>
              ),
            }
          }}
        />
        <datalist id={`${id}-pages`}>
          {valueOptions.pages.map((v) => (
            <option key={v} value={v} />
          ))}
        </datalist>
        <datalist id={`${id}-events`}>
          {valueOptions.events.map((v) => (
            <option key={v} value={v} />
          ))}
        </datalist>
      </div>

      <fieldset className="flex min-w-0 flex-col gap-3">
        <legend className="mb-1.5 text-headline text-fg">{t('Options')}</legend>
        <div className="flex flex-col gap-1.5">
          <label htmlFor={`${id}-mode`} className="text-callout text-fg">
            {t('Count')}
          </label>
          <Select
            id={`${id}-mode`}
            value={form.mode}
            onValueChange={(v) =>
              patch({
                mode: v as Definition['mode'],
                window_seconds:
                  v === 'across_visits' && !form.window_seconds ? 86400 : form.window_seconds,
              })
            }
            options={[
              { value: 'same_visit', label: t('Within one visit'), disabled: span },
              { value: 'across_visits', label: t('Across visits of the same visitor') },
            ]}
          />
          {across && (
            <p className="text-callout text-fg-muted">
              {!group
                ? t(
                    'Without consent, visitor ids change every day (UTC), so visits are linked within one day; visitors who accepted tracking are linked across days.',
                  )
                : sharing && honestLabel(sharing)
                  ? honestLabel(sharing)
                  : t(
                      'Recognize visitors across websites and apps is off, so steps on different websites or apps don’t join.',
                    )}
            </p>
          )}
        </div>
        <div className="flex flex-col gap-1.5">
          <label htmlFor={`${id}-window`} className="text-callout text-fg">
            {t('Time limit from first to last step')}
          </label>
          <Select
            id={`${id}-window`}
            value={String(form.window_seconds)}
            onValueChange={(v) => patch({ window_seconds: Number(v) })}
            options={WINDOWS.map((w) => ({
              value: String(w.value),
              label: w.label,
              disabled: across && w.value === 0,
            }))}
          />
        </div>
        <label className="flex items-start gap-2 text-callout text-fg">
          <input
            type="checkbox"
            className="mt-0.5 size-4 accent-(--fg)"
            checked={form.strict_order}
            onChange={(e) => patch({ strict_order: e.target.checked })}
          />
          <span>
            {tr('Steps must follow each other directly{span}', {
              span: (
                <span className="block text-fg-muted">
                  {t('No other pages between two steps.')}
                </span>
              ),
            })}
          </span>
        </label>
      </fieldset>

      {allErrors.steps.some(Boolean) || !site.first_event_at ? (
        <p className="rounded-md bg-subtle p-3 text-callout text-fg-muted">
          {site.first_event_at
            ? t('Complete the steps to see a preview.')
            : t('The preview appears once there is data.')}
        </p>
      ) : (
        <Preview site={site} def={def} />
      )}

      {funnel && (
        <div className="mt-auto flex flex-wrap items-center justify-between gap-3 border-t pt-4">
          <p className="text-callout text-fg-muted">
            {dirty
              ? t('Save or discard your changes first.')
              : funnel.archived
                ? t('Restoring lists it again.')
                : t('Archiving hides it from the list; nothing is lost.')}
          </p>
          <span className="flex gap-2">
            <Button
              aria-disabled={dirty || undefined}
              onClick={() =>
                !dirty &&
                save.mutate(
                  { id: funnel.id, archived: !funnel.archived },
                  { onSuccess: (f) => onSaved(f, false) },
                )
              }
            >
              {funnel.archived ? t('Restore funnel') : t('Archive funnel')}
            </Button>
            <Button className="text-danger" onClick={() => setDeleting(true)}>
              {t('Delete')}
            </Button>
          </span>
        </div>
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
        saveLabel={funnel ? t('Save changes') : t('Create funnel')}
        saveDisabled={Boolean(funnel) && !dirty}
        saving={save.isPending}
        onSave={submitForm}
      />
    </div>
  )
}

/** The property conditions of an event step, suggesting that event's property keys. */
function StepConditions({
  site,
  step,
  event,
  conditions,
  onChange,
}: {
  site: Site
  step: number
  event: string
  conditions: PropCondition[]
  onChange: (c: PropCondition[]) => void
}) {
  const name = useDebounced(event, 400)
  const keys = usePropKeys(name ? site.id : undefined, name).data ?? []
  return (
    <PropConditions
      label={t('Step {i} property conditions', { i: step })}
      conditions={conditions}
      onChange={onChange}
      keys={keys}
    />
  )
}

/** Top pages and custom events of the last 30 days for the value autocomplete (native datalist). */

export function useValueOptions(site: Site) {
  const tz = site.timezone || 'UTC'
  const period = periods(30, ymd(new Date(), tz)).current
  const base = { site_ids: [site.id], timezone: tz, ...period, limit: 50 }
  const pages = useStats({ ...base, metrics: ['pageviews'], dimensions: ['page'] })
  const events = useStats({
    ...base,
    metrics: ['events'],
    dimensions: ['event_name'],
    sort: [{ field: 'events', desc: true }],
  })
  const values = (d: typeof pages.data, dim: string, metric: string) =>
    d
      ? toRecords(d)
          .filter((r) => Number(r[metric] ?? 0) > 0)
          .map((r) => String(r[dim] ?? ''))
          .filter(Boolean)
      : []
  return {
    pages: values(pages.data, 'page', 'pageviews'),
    events: values(events.data, 'event_name', 'events'),
  }
}

export function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const item = setTimeout(() => setV(value), ms)
    return () => clearTimeout(item)
  }, [value, ms])
  return v
}

/** "Would have converted 184 of 2,310 visits (8.0 %)" + mini step bars, last 30 days. */
function Preview({ site, def }: { site: Site; def: Definition }) {
  const tz = site.timezone || 'UTC'
  const key = useDebounced(JSON.stringify(def), 500)
  const period = periods(30, ymd(new Date(), tz)).current
  const body = { ...(JSON.parse(key) as Definition), ...period, timezone: tz }
  const q = useFunnelPreview(site.id, body)
  const siteName = useSiteName(site)
  const unit = def.mode === 'across_visits' ? 'visitors' : 'visits'
  const r = q.data
  const entered = r?.steps[0]?.count ?? 0
  const done = r?.steps[r.steps.length - 1]?.count ?? 0
  return (
    <section aria-label={t('Preview')} className="flex flex-col gap-2 rounded-md bg-subtle p-3">
      <p className="text-callout text-fg-muted">{t('Would have converted in the last 30 days')}</p>
      <p aria-live="polite" className="text-body text-fg tabular-nums">
        {q.isError ? (
          <span className="text-danger">{q.error.message}</span>
        ) : !r || q.isFetching ? (
          <span className="text-fg-muted">{t('Counting…')}</span>
        ) : (
          <>
            {tr('{span} of {entered} {unit} who entered', {
              span: <span className="text-title2">{formatCount(done)}</span>,
              entered: formatCount(entered),
              unit: unitWord(unit),
            })}
            {entered > 0 && (
              <span className="text-callout text-fg-muted"> · {formatPercent(done / entered)}</span>
            )}
          </>
        )}
      </p>
      {r && !q.isError && (
        <div className="refetching" aria-busy={q.isFetching || undefined}>
          <FunnelBars result={r} unit={unit} siteName={siteName} compact />
        </div>
      )}
    </section>
  )
}
