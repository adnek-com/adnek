import { X } from 'lucide-react'
import { useId } from 'react'
import { Combobox, type ComboboxOption } from '@/components/ui/combobox'
import { Field, Input, Label } from '@/components/ui/input'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { useCatalog } from '@/lib/api/client'
import { countryName } from '@/lib/format'
import { lower, t } from '@/lib/i18n'
import { useCalculatedMetrics } from '@/lib/metrics'
import { REGION_MAP_COUNTRIES } from '@/lib/region-names'
import type { Widget } from './dashboards-api'

const MAX_METRICS: Partial<Record<Widget['type'], number>> = { kpi: 6, breakdown: 3 }

/**
 * The spec fields of one widget (dashboards.md §6): the add dialog and the Configure sheet both
 * use them; every change applies at once (the preview / the widget on the page).
 */
export function WidgetFields({
  widget,
  onChange,
  orgId,
}: {
  widget: Widget
  onChange: (w: Widget) => void
  /** The dashboard's org: its calculated metrics are offered too. */
  orgId?: number
}) {
  const catalog = useCatalog()
  const calcs = useCalculatedMetrics(orgId).data ?? []
  const set = (patch: Partial<Widget>) => onChange({ ...widget, ...patch })
  const metricOptions: ComboboxOption[] = [
    ...(catalog.data?.metrics ?? []).map((m) => ({
      value: m.id,
      label: m.name,
      hint: m.description,
    })),
    ...calcs.map((c) => ({
      value: c.metric,
      label: c.name,
      hint: t('Calculated metric'),
      group: t('Calculated metrics'),
    })),
  ]

  const dimensionOptions: ComboboxOption[] = (catalog.data?.dimensions ?? [])
    .filter((d) => d.sensitivity !== 'visitor')
    .map((d) => ({ value: d.id, label: d.name, hint: d.description }))
  const metricLabel = (id: string) => metricOptions.find((o) => o.value === id)?.label ?? id
  const metrics = widget.metrics ?? []
  const item = widget.type
  return (
    <div className="flex flex-col gap-4">
      <Field label={t('Title')} helper={t('Leave empty to name it after what it shows.')}>
        <Input
          value={widget.title ?? ''}
          maxLength={100}
          onChange={(e) => set({ title: e.target.value })}
        />
      </Field>
      {(item === 'kpi' || item === 'breakdown') && (
        <MetricList
          label={item === 'kpi' ? t('Metrics') : t('Columns')}
          max={MAX_METRICS[item] ?? 1}
          value={metrics}
          options={metricOptions}
          name={metricLabel}
          onChange={(m) => set({ metrics: m })}
        />
      )}
      {(item === 'timeseries' || item === 'map') && (
        <Field label={t('Metric')}>
          <Combobox
            label={t('Metric')}
            value={metrics[0]}
            options={metricOptions}
            onValueChange={(m) => set({ metrics: [m] })}
          />
        </Field>
      )}
      {item === 'breakdown' && (
        <>
          <Field label={t('Dimension')}>
            <Combobox
              label={t('Dimension')}
              value={widget.dimension}
              options={dimensionOptions}
              onValueChange={(d) => set({ dimension: d })}
            />
          </Field>
          <Field label={t('Rows')}>
            <Select
              value={String(widget.limit ?? 10)}
              onValueChange={(v) => set({ limit: Number(v) })}
              options={['5', '10', '20', '50'].map((v) => ({ value: v, label: v }))}
            />
          </Field>
        </>
      )}
      {item === 'timeseries' && (
        <div className="flex flex-col gap-1.5">
          <span className="text-headline text-fg">{t('Per')}</span>
          <SegmentedControl
            label={t('Time bucket')}
            value={widget.interval ?? 'day'}
            onValueChange={(v) => set({ interval: v })}
            options={[
              { value: 'day', label: t('Day') },
              { value: 'week', label: t('Week') },
              { value: 'month', label: t('Month') },
            ]}
          />
        </div>
      )}
      {item === 'map' && (
        <Field label={t('Area')}>
          <Combobox
            label={t('Area')}
            value={widget.geo ?? 'world'}
            onValueChange={(g) => set({ geo: g })}
            options={[
              { value: 'world', label: t('World (countries)') },
              { value: 'europe', label: t('Europe (countries)') },
              ...REGION_MAP_COUNTRIES.map((c) => ({
                value: c,
                label: `${countryName(c)} (regions)`,
              })),
            ]}
          />
        </Field>
      )}
      {item === 'goals' && (
        <Field
          label={t('Goals shown')}
          helper={t('Active goals in the order of Settings › Goals.')}
        >
          <Select
            value={String(widget.limit ?? 5)}
            onValueChange={(v) => set({ limit: Number(v) })}
            options={['3', '5', '10'].map((v) => ({ value: v, label: v }))}
          />
        </Field>
      )}
      {item === 'text' && (
        <Field
          label={t('Text')}
          helper={t(
            'Markdown: # heading, **bold**, *italic*, `code`, - list, [link](https://…). HTML is shown as text.',
          )}
        >
          <textarea
            value={widget.text ?? ''}
            maxLength={4000}
            rows={8}
            onChange={(e) => set({ text: e.target.value })}
            className="w-full rounded-md border border-border-input bg-card px-2.5 py-2 font-mono text-callout text-fg focus-visible:border-ring"
          />
        </Field>
      )}
    </div>
  )
}

function MetricList({
  label,
  max,
  value,
  options,
  name,
  onChange,
}: {
  label: string
  max: number
  value: string[]
  options: ComboboxOption[]
  name: (id: string) => string
  onChange: (v: string[]) => void
}) {
  const id = useId()
  return (
    <div className="flex flex-col gap-1.5">
      <Label id={id}>{label}</Label>
      <ul aria-labelledby={id} className="flex flex-wrap gap-1.5">
        {value.map((m) => (
          <li
            key={m}
            className="inline-flex min-h-(--chip-h) items-center gap-1 rounded-full border bg-subtle pr-1 pl-2.5 text-callout text-fg"
          >
            {name(m)}
            {value.length > 1 && (
              <button
                type="button"
                aria-label={t('Remove {name}', { name: name(m) })}
                onClick={() => onChange(value.filter((x) => x !== m))}
                className="hit-area inline-flex size-5 items-center justify-center rounded-full text-fg-muted hover:bg-muted hover:text-fg"
              >
                <X aria-hidden="true" className="size-3" />
              </button>
            )}
          </li>
        ))}
      </ul>
      {value.length < max ? (
        <Combobox
          label={t('Add to {label}', { label: lower(label) })}
          placeholder={t('Add a metric…')}
          options={options.filter((o) => !value.includes(o.value))}
          onValueChange={(m) => onChange([...value, m])}
        />
      ) : (
        <p className="text-callout text-fg-muted">
          {t('At most {max}. Remove one to add another.', { max })}
        </p>
      )}
    </div>
  )
}
