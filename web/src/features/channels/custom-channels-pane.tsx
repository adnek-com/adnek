import { ArrowDown, ArrowUp, Pencil, Plus, Trash2, X } from 'lucide-react'
import { useRef, useState } from 'react'
import { CollectionPage, NoAccess } from '@/components/settings/page'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import {
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Sheet,
  SheetContent,
} from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Field, Input } from '@/components/ui/input'
import { Select } from '@/components/ui/select'
import { toast } from '@/components/ui/toast'
import { holds, type MeOrg, useCurrentOrg } from '@/features/iam/api'
import { dimensionValueLabel, formatCount } from '@/lib/format'
import { t } from '@/lib/i18n'
import {
  CHANNEL_IDS,
  type ChannelCondition,
  type ChannelField,
  type ChannelOp,
  type ChannelRule,
  FIELDS,
  MAX_CONDITIONS,
  MAX_NAME,
  MAX_RULES,
  MAX_VALUE,
  moveRule,
  OPS,
  ruleError,
  ruleSummary,
  useChannelRules,
  useSaveChannelRules,
} from './channels-api'

type Opened = number | 'new' | null
type Row = ChannelRule & { index: number }

/**
 * Organization › Custom channels: ordered rules that name a visit's channel from its UTM fields, referrer or
 * built-in channel (first match wins), queried as the dimension custom_channel. Every change saves the list.
 */
export function CustomChannelsPane() {
  const org = useCurrentOrg()
  if (!org) return <NoAccess pane={t('Custom channels')} reason={t('an organization')} />
  return <Rules key={org.id} org={org} />
}

function Rules({ org }: { org: MeOrg }) {
  const rules = useChannelRules(org.id)
  const save = useSaveChannelRules(org.id)
  const canEdit = holds(org.permissions, 'org:manage')
  const [open, setOpen] = useState<Opened>(null)
  const newButton = useRef<HTMLButtonElement>(null)
  const all = rules.data ?? []
  const rows: Row[] = all.map((r, index) => ({ ...r, index }))

  const write = (next: ChannelRule[], done: string) =>
    save.mutate(next, {
      onSuccess: () => toast({ title: done, tone: 'success' }),
      onError: (e) =>
        toast({ title: t('Couldn’t save the rules'), description: e.message, tone: 'error' }),
    })

  const columns: DataTableColumn<Row>[] = [
    {
      id: 'order',
      header: t('Order'),
      sortable: false,
      kind: 'metric',
      className: 'w-20',
      value: (r) => r.index,
      render: (r) => formatCount(r.index + 1),
    },
    {
      id: 'name',
      header: t('Custom channel'),
      sortable: false,
      kind: 'dimension',
      value: (r) => r.name,
      render: (r) => <span className="font-medium">{r.name}</span>,
    },
    {
      id: 'when',
      header: t('When'),
      sortable: false,
      kind: 'dimension',
      value: (r) => ruleSummary(r),
      render: (r) => <span className="text-fg-muted">{ruleSummary(r)}</span>,
      title: (r) => ruleSummary(r),
      className: '@max-3xl/table:hidden',
    },
  ]

  return (
    <CollectionPage
      title={t('Custom channels')}
      lede={t(
        'Group traffic your own way, e.g. UTM medium influencer as Influencer. Rules apply in order to every website and app of the organization, including past visits; visits no rule matches keep their channel.',
      )}
      readOnly={!canEdit}
      action={
        canEdit &&
        all.length < MAX_RULES && (
          <Button
            ref={newButton}
            variant="primary"
            aria-haspopup="dialog"
            onClick={() => setOpen('new')}
          >
            <Plus aria-hidden="true" />
            {t('New rule')}
          </Button>
        )
      }
      footnote={
        all.length > 0 &&
        t(
          'Reports show them as Custom channel, next to the built-in Channel, and in goal attribution.',
        )
      }
      sheet={
        open !== null && (
          <Sheet open onOpenChange={(o) => !o && setOpen(null)}>
            <SheetContent>
              <Editor
                key={open}
                rule={typeof open === 'number' ? all[open] : undefined}
                saving={save.isPending}
                error={save.error?.message}
                onSave={(rule) => {
                  const next =
                    typeof open === 'number'
                      ? all.map((r, i) => (i === open ? rule : r))
                      : [...all, rule]
                  save.mutate(next, {
                    onSuccess: () => {
                      toast({
                        title:
                          typeof open === 'number'
                            ? t('Changes saved')
                            : t('{name} created', { name: rule.name }),
                        tone: 'success',
                      })
                      setOpen(null)
                      newButton.current?.focus()
                    },
                  })
                }}
                onDelete={
                  typeof open === 'number'
                    ? () =>
                        save.mutate(
                          all.filter((_, i) => i !== open),
                          {
                            onSuccess: () => {
                              toast({
                                title: t('{name} deleted', { name: all[open]?.name ?? '' }),
                                tone: 'success',
                              })
                              setOpen(null)
                            },
                          },
                        )
                    : undefined
                }
                onClose={() => {
                  save.reset()
                  setOpen(null)
                  newButton.current?.focus()
                }}
              />
            </SheetContent>
          </Sheet>
        )
      }
    >
      <DataTable
        caption={t('Custom channel rules of {name}, first match wins', { name: org.name })}
        columns={columns}
        rows={rows}
        rowId={(r) => String(r.index)}
        rowHeight="single"
        // The order is the rules' priority: never re-sorted.
        sort={{ id: 'order', desc: false }}
        onRowActivate={canEdit ? (r) => setOpen(r.index) : undefined}
        selectedId={typeof open === 'number' ? String(open) : undefined}
        rowActions={
          canEdit
            ? [
                { label: t('Edit rule'), icon: Pencil, onSelect: (r) => setOpen(r.index) },
                {
                  label: t('Move up'),
                  icon: ArrowUp,
                  hidden: (r) => r.index === 0,
                  onSelect: (r) => write(moveRule(all, r.index, r.index - 1), t('Order saved')),
                },
                {
                  label: t('Move down'),
                  icon: ArrowDown,
                  hidden: (r) => r.index === all.length - 1,
                  onSelect: (r) => write(moveRule(all, r.index, r.index + 1), t('Order saved')),
                },
                {
                  label: t('Delete rule'),
                  icon: Trash2,
                  destructive: true,
                  separatorBefore: true,
                  onSelect: (r) =>
                    write(
                      all.filter((_, i) => i !== r.index),
                      t('{name} deleted', { name: r.name }),
                    ),
                },
              ]
            : undefined
        }
        loading={rules.isPending}
        loadingRows={3}
        error={rules.isError ? rules.error.message : undefined}
        onRetry={() => void rules.refetch()}
        listRow={{ secondary: (r) => ruleSummary(r) }}
        empty={
          <EmptyState title={t('No custom channels yet')}>
            {t('Until you add a rule, Custom channel shows the built-in channel.')}
          </EmptyState>
        }
      />
    </CollectionPage>
  )
}

const blank = (): ChannelCondition => ({ field: 'utm_medium', op: 'eq', value: '' })

/** The sheet body: name and conditions (all must match); delete for an existing rule. */
function Editor({
  rule,
  saving,
  error,
  onSave,
  onDelete,
  onClose,
}: {
  rule?: ChannelRule
  saving: boolean
  error?: string
  onSave: (rule: ChannelRule) => void
  onDelete?: () => void
  onClose: () => void
}) {
  const [form, setForm] = useState<ChannelRule>(
    rule ? structuredClone(rule) : { name: '', conditions: [blank()] },
  )
  const [submitted, setSubmitted] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const problem = ruleError(form)
  const dirty = JSON.stringify(form) !== JSON.stringify(rule)
  const setCond = (i: number, p: Partial<ChannelCondition>) =>
    setForm((f) => ({
      ...f,
      conditions: f.conditions.map((c, j) => (j === i ? { ...c, ...p } : c)),
    }))

  function submit() {
    setSubmitted(true)
    if (problem || saving) return
    onSave({
      name: form.name.trim(),
      conditions: form.conditions.map((c) => ({ ...c, value: c.value.trim() })),
    })
  }

  return (
    <form
      className="contents"
      noValidate
      onSubmit={(e) => {
        e.preventDefault()
        submit()
      }}
    >
      <DialogHeader>
        <DialogTitle>{rule ? rule.name : t('New custom channel')}</DialogTitle>
        <DialogDescription>
          {t('Visits that match every condition get this channel, unless an earlier rule matched.')}
        </DialogDescription>
      </DialogHeader>
      {error && <Banner tone="danger">{error}</Banner>}
      <Field label={t('Name')}>
        <Input
          value={form.name}
          maxLength={MAX_NAME}
          autoComplete="off"
          placeholder={t('e.g. {example}', { example: 'Influencer' })}
          onChange={(e) => setForm({ ...form, name: e.target.value })}
        />
      </Field>
      <fieldset className="flex min-w-0 flex-col gap-2">
        <legend className="mb-1.5 text-headline text-fg">{t('Conditions')}</legend>
        {form.conditions.map((c, i) => (
          <div
            // biome-ignore lint/suspicious/noArrayIndexKey: rows have no identity; order is the identity.
            key={i}
            className="grid grid-cols-[minmax(0,1fr)_minmax(0,8rem)_minmax(0,1fr)_auto] items-center gap-2"
          >
            <Select
              aria-label={t('Condition {n} field', { n: i + 1 })}
              value={c.field}
              onValueChange={(v) =>
                setCond(i, {
                  field: v as ChannelField,
                  ...(v === 'channel'
                    ? { value: 'social' }
                    : c.field === 'channel'
                      ? { value: '' }
                      : {}),
                })
              }
              options={FIELDS}
            />
            <Select
              aria-label={t('Condition {n} operator', { n: i + 1 })}
              value={c.op}
              onValueChange={(v) => setCond(i, { op: v as ChannelOp })}
              options={OPS}
            />
            {c.field === 'channel' && (c.op === 'eq' || c.op === 'neq') ? (
              <Select
                aria-label={t('Condition {n} value', { n: i + 1 })}
                value={c.value}
                onValueChange={(v) => setCond(i, { value: v })}
                options={CHANNEL_IDS.map((id) => ({
                  value: id,
                  label: dimensionValueLabel('channel', id),
                }))}
              />
            ) : (
              <Input
                aria-label={t('Condition {n} value', { n: i + 1 })}
                aria-invalid={submitted && !c.value.trim() ? true : undefined}
                value={c.value}
                maxLength={MAX_VALUE}
                autoComplete="off"
                spellCheck={false}
                placeholder={t('e.g. {example}', {
                  example: FIELDS.find((f) => f.value === c.field)?.example ?? '',
                })}
                className="font-mono placeholder:font-sans"
                onChange={(e) => setCond(i, { value: e.target.value })}
              />
            )}
            <Button
              size="icon-sm"
              variant="ghost"
              disabled={form.conditions.length === 1}
              aria-label={t('Remove condition {n}', { n: i + 1 })}
              onClick={() =>
                setForm({ ...form, conditions: form.conditions.filter((_, j) => j !== i) })
              }
            >
              <X aria-hidden="true" />
            </Button>
          </div>
        ))}
        {form.conditions.length < MAX_CONDITIONS && (
          <Button
            variant="ghost"
            size="sm"
            className="-ml-2 self-start"
            onClick={() => setForm({ ...form, conditions: [...form.conditions, blank()] })}
          >
            <Plus aria-hidden="true" />
            {t('Add condition')}
          </Button>
        )}
        <p className="text-callout text-fg-muted">
          {t('All conditions must match. Upper and lower case are the same.')}
        </p>
        {submitted && problem && (
          <p role="alert" className="text-callout text-danger">
            {problem}
          </p>
        )}
      </fieldset>
      <DialogFooter className="justify-between">
        {deleting && rule && onDelete ? (
          <>
            <p role="status" className="text-callout text-fg">
              {t('Delete {name}? Reports show the built-in channel for its visits again.', {
                name: rule.name,
              })}
            </p>
            <span className="flex gap-3">
              <Button type="button" autoFocus onClick={() => setDeleting(false)}>
                {t('Cancel')}
              </Button>
              <Button type="button" variant="danger" loading={saving} onClick={onDelete}>
                {t('Delete')}
              </Button>
            </span>
          </>
        ) : (
          <>
            <span>
              {rule && onDelete && (
                <Button type="button" className="text-danger" onClick={() => setDeleting(true)}>
                  {t('Delete…')}
                </Button>
              )}
            </span>
            <span className="flex gap-3">
              <Button type="button" onClick={onClose}>
                {t('Cancel')}
              </Button>
              <Button
                type="submit"
                variant="primary"
                disabled={Boolean(rule) && !dirty}
                loading={saving}
              >
                {rule ? t('Save changes') : t('Create rule')}
              </Button>
            </span>
          </>
        )}
      </DialogFooter>
    </form>
  )
}
