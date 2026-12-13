import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Pencil, Trash2 } from 'lucide-react'
import { type FormEvent, useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { Combobox, type ComboboxOption } from '@/components/ui/combobox'
import { DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/input'
import { Select } from '@/components/ui/select'
import { errorText } from '@/features/iam/api'
import { api, unwrap } from '@/lib/api/client'
import { t } from '@/lib/i18n'
import { type CalculatedMetric, useCalculatedMetrics } from '@/lib/metrics'

type Fields = Pick<CalculatedMetric, 'name' | 'op' | 'metric_a' | 'metric_b' | 'format'>

const OPS: { value: Fields['op']; label: string }[] = [
  { value: 'ratio', label: t('divided by') },
  { value: 'difference', label: t('minus') },
]
const FORMATS: { value: Fields['format']; label: string }[] = [
  { value: 'number', label: t('Number') },
  { value: 'percent', label: t('Percent') },
  { value: 'currency', label: t('Amount (currency)') },
]

/** "Pageviews ÷ Visitors" — a calculated metric's formula with metric names. */
export function formulaOf(m: Fields, name: (id: string) => string) {
  return `${name(m.metric_a)} ${m.op === 'ratio' ? '÷' : '−'} ${name(m.metric_b)}`
}

/** Creates (no id) or changes a calculated metric of org; refreshes the list and figures. */
function useSaveCalc(orgId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...body }: Fields & { id?: number }) =>
      id === undefined
        ? unwrap(
            api.POST('/api/v1/orgs/{id}/calculated-metrics', {
              params: { path: { id: orgId } },
              body,
            }),
          )
        : unwrap(
            api.PATCH('/api/v1/orgs/{id}/calculated-metrics/{metricId}', {
              params: { path: { id: orgId, metricId: id } },
              body,
            }),
          ),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['calc-metrics', orgId] })
      qc.invalidateQueries({ queryKey: ['query'] })
    },
  })
}

function useDeleteCalc(orgId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (id: number) => {
      const { error, response } = await api.DELETE(
        '/api/v1/orgs/{id}/calculated-metrics/{metricId}',
        { params: { path: { id: orgId, metricId: id } } },
      )
      if (!response.ok) await unwrap(Promise.resolve({ error, response })) // 204 has no body
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ['calc-metrics', orgId] }),
  })
}

const blank: Fields = {
  name: '',
  op: 'ratio',
  metric_a: '',
  metric_b: '',
  format: 'number',
}

/**
 * The org's calculated metrics (a ratio or difference of two metrics): the list with edit and delete, and one
 * form for a new or the chosen metric. `options` are the metrics a formula can use (no calculated ones).
 */
export function CalcMetricsDialog({
  orgId,
  options,
  canEdit,
  onCreated,
}: {
  orgId: number
  options: ComboboxOption[]
  canEdit: boolean
  /** After a create, e.g. add the new metric to the report. */
  onCreated?: (metricId: string) => void
}) {
  const list = useCalculatedMetrics(orgId).data ?? []
  const save = useSaveCalc(orgId)
  const remove = useDeleteCalc(orgId)
  const [editing, setEditing] = useState<number | undefined>()
  const [form, setForm] = useState<Fields>(blank)
  const [submitted, setSubmitted] = useState(false)
  const name = (id: string) => options.find((o) => o.value === id)?.label ?? id
  const set = (p: Partial<Fields>) => {
    save.reset()
    setForm((f) => ({ ...f, ...p }))
  }
  const errors = {
    name: form.name.trim() ? undefined : t('Enter a name.'),
    metric_a: form.metric_a ? undefined : t('Choose a metric.'),
    metric_b: form.metric_b ? undefined : t('Choose a metric.'),
  }
  const shown: Partial<typeof errors> = submitted ? errors : {}

  function edit(m: CalculatedMetric) {
    setEditing(m.id)
    setSubmitted(false)
    save.reset()
    setForm({
      name: m.name,
      op: m.op,
      metric_a: m.metric_a,
      metric_b: m.metric_b,
      format: m.format,
    })
  }
  function reset() {
    setEditing(undefined)
    setSubmitted(false)
    setForm(blank)
  }
  function submit(e: FormEvent) {
    e.preventDefault()
    setSubmitted(true)
    if (Object.values(errors).some(Boolean) || save.isPending) return
    save.mutate(
      { ...form, name: form.name.trim(), id: editing },
      {
        onSuccess: (m) => {
          if (editing === undefined) onCreated?.(m.metric)
          reset()
        },
      },
    )
  }

  return (
    <DialogContent aria-describedby={undefined}>
      <DialogHeader>
        <DialogTitle>{t('Calculated metrics')}</DialogTitle>
      </DialogHeader>
      {list.length > 0 && (
        <ul className="flex flex-col divide-y rounded-md border">
          {list.map((m) => (
            <li key={m.id} className="flex min-h-(--control-h) items-center gap-2 px-3 py-1.5">
              <span className="min-w-0 flex-1">
                <span className="block truncate text-body text-fg">{m.name}</span>
                <span className="block truncate text-callout text-fg-muted">
                  {formulaOf(m, name)}
                </span>
              </span>
              {canEdit && (
                <>
                  <Button
                    size="icon-sm"
                    variant="ghost"
                    aria-label={t('Edit {name}', { name: m.name })}
                    aria-pressed={editing === m.id}
                    onClick={() => edit(m)}
                  >
                    <Pencil aria-hidden="true" />
                  </Button>
                  <Button
                    size="icon-sm"
                    variant="ghost"
                    aria-label={t('Delete {name}', { name: m.name })}
                    onClick={() =>
                      remove.mutate(m.id, { onSuccess: () => editing === m.id && reset() })
                    }
                  >
                    <Trash2 aria-hidden="true" />
                  </Button>
                </>
              )}
            </li>
          ))}
        </ul>
      )}
      {(save.error || remove.error) && (
        <Banner tone="danger">{errorText(save.error ?? remove.error)}</Banner>
      )}
      {canEdit ? (
        <form onSubmit={submit} className="flex flex-col gap-4" noValidate>
          <Field label={t('Name')} error={shown.name}>
            <Input
              value={form.name}
              maxLength={100}
              autoComplete="off"
              placeholder={t('e.g. Pages per visitor')}
              onChange={(e) => set({ name: e.target.value })}
            />
          </Field>
          <div className="grid grid-cols-[minmax(0,1fr)_minmax(0,9rem)_minmax(0,1fr)] items-end gap-2 max-sm:grid-cols-1">
            <Field label={t('Metric')} error={shown.metric_a}>
              <Combobox
                label={t('First metric')}
                value={form.metric_a || undefined}
                placeholder={t('Choose…')}
                options={options}
                onValueChange={(v) => set({ metric_a: v })}
              />
            </Field>
            <Field label={t('Operation')}>
              <Select
                value={form.op}
                onValueChange={(v) => set({ op: v as Fields['op'] })}
                options={OPS}
              />
            </Field>
            <Field label={t('Metric')} error={shown.metric_b}>
              <Combobox
                label={t('Second metric')}
                value={form.metric_b || undefined}
                placeholder={t('Choose…')}
                options={options}
                onValueChange={(v) => set({ metric_b: v })}
              />
            </Field>
          </div>
          <Field
            label={t('Format')}
            helper={
              form.op === 'ratio' && form.format === 'percent'
                ? t('The ratio is multiplied by 100.')
                : undefined
            }
          >
            <Select
              value={form.format}
              onValueChange={(v) => set({ format: v as Fields['format'] })}
              options={FORMATS}
            />
          </Field>
          <DialogFooter>
            {editing !== undefined && (
              <Button type="button" onClick={reset}>
                {t('Cancel')}
              </Button>
            )}
            <Button type="submit" variant="primary" loading={save.isPending}>
              {editing === undefined ? t('Add metric') : t('Save changes')}
            </Button>
          </DialogFooter>
        </form>
      ) : (
        list.length === 0 && (
          <p className="text-callout text-fg-muted">{t('No calculated metrics yet.')}</p>
        )
      )}
    </DialogContent>
  )
}
