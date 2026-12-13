import { UserCheck } from 'lucide-react'
import { type FormEvent, useId, useState } from 'react'
import { Button } from '@/components/ui/button'
import { ComboboxList } from '@/components/ui/combobox'
import { Input, Label } from '@/components/ui/input'
import { Select } from '@/components/ui/select'
import { useCan } from '@/features/iam/api'
import { usePrivacy } from '@/features/privacy/privacy-api'
import { useCustomDimensions } from '@/features/tracking/tracking-api'
import { toRecords, useStats } from '@/lib/api/client'
import { AREAS, dimensionName } from '@/lib/areas'
import { type FilterChip, type FilterOp, OP_LABELS, SUPPORTED_OPS } from '@/lib/filters'
import { dimensionValueLabel, formatCount } from '@/lib/format'
import { t } from '@/lib/i18n'
import { useSite } from './site-context'

const DIMENSIONS = AREAS.flatMap((a) =>
  a.tabs.map((item) => ({ value: item.id, label: dimensionName(item.id), group: a.label })),
)

/**
 * §5.5 "Add filter": dimension → operator → value (type-ahead from the top values with visitor
 * counts, native datalist). Used for new chips and for editing an existing chip.
 */
export function FilterBuilder({
  initial,
  onApply,
}: {
  initial?: FilterChip
  onApply: (chip: FilterChip) => void
}) {
  const id = useId()
  const [dimension, setDimension] = useState(initial?.dimension)
  const [op, setOp] = useState<FilterOp>(initial?.op ?? 'is')
  const [value, setValue] = useState(initial?.values.join(', ') ?? '')
  const [invalid, setInvalid] = useState(false)
  // The site's active custom dimensions and, with visits:read, user ids.
  const { site } = useSite()
  const custom = (useCustomDimensions(site.id).data ?? []).filter((d) => d.active)
  const canVisits = useCan('visits:read')
  const options = [
    ...DIMENSIONS.filter((d) => canVisits || !AREAS.find((a) => a.label === d.group)?.perm),
    ...custom.map((d) => ({ value: d.dimension, label: d.name, group: t('Custom dimensions') })),
  ]
  // The logged-in users shortcut: shown where user ids can exist (a group: on any member).
  const userIds = usePrivacy(site.kind === 'group' ? undefined : site.id).data?.user_id_enabled
  const signedIn = site.kind === 'group' || Boolean(userIds)
  const nameOf = (id: string) => custom.find((d) => d.dimension === id)?.name ?? dimensionName(id)

  if (!dimension) {
    return (
      <div className="w-72">
        <p className="px-2 pt-1 pb-2 text-headline text-fg-muted">{t('Filter by')}</p>
        {signedIn && !initial && (
          <Button
            variant="ghost"
            className="mb-1 w-full justify-start"
            onClick={() => onApply({ dimension: 'signed_in', op: 'is', values: ['yes'] })}
          >
            <UserCheck aria-hidden="true" />
            {t('Logged-in users only')}
          </Button>
        )}
        <ComboboxList
          options={options}
          groups={AREAS.map((a) => a.label)}
          searchPlaceholder={t('Search dimensions…')}
          emptyText={t('No dimension matches')}
          onSelect={setDimension}
        />
      </div>
    )
  }

  const multi = op === 'is' || op === 'is_not'
  function submit(e: FormEvent) {
    e.preventDefault()
    if (!dimension) return
    const values = (multi ? value.split(',') : [value]).map((v) => v.trim()).filter(Boolean)
    if (values.length) onApply({ dimension, op, values })
    else setInvalid(true)
  }
  return (
    <form onSubmit={submit} className="flex w-80 flex-col gap-4 p-1">
      <p className="text-title2 text-fg">{nameOf(dimension)}</p>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${id}-op`}>{t('Condition')}</Label>
        <Select
          id={`${id}-op`}
          value={op}
          onValueChange={(v) => setOp(v as FilterOp)}
          options={SUPPORTED_OPS.map((o) => ({ value: o, label: OP_LABELS[o] }))}
        />
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${id}-value`}>{t('Value')}</Label>
        <Input
          id={`${id}-value`}
          autoFocus
          list={`${id}-values`}
          value={value}
          onChange={(e) => {
            setValue(e.target.value)
            setInvalid(false)
          }}
          aria-invalid={invalid || undefined}
          aria-describedby={invalid ? `${id}-error` : multi ? `${id}-hint` : undefined}
          autoComplete="off"
        />
        {invalid && (
          <p id={`${id}-error`} role="alert" className="text-callout text-danger">
            {t('Enter a value to filter by.')}
          </p>
        )}
        {multi && !invalid && (
          <p id={`${id}-hint`} className="text-callout text-fg-muted">
            {t('Separate several values with commas; they match any of them.')}
          </p>
        )}
        <ValueOptions id={`${id}-values`} dimension={dimension} />
      </div>
      <div className="flex justify-between gap-3">
        {!initial && (
          <Button type="button" variant="ghost" onClick={() => setDimension(undefined)}>
            {t('Back')}
          </Button>
        )}
        <Button type="submit" variant="primary" className="ml-auto">
          {initial ? t('Update filter') : t('Add filter')}
        </Button>
      </div>
    </form>
  )
}

function ValueOptions({ id, dimension }: { id: string; dimension: string }) {
  const { base, period } = useSite()
  const q = useStats({
    site_ids: base.site_ids,
    timezone: base.timezone,
    ...period,
    metrics: ['visitors'],
    dimensions: [dimension],
    limit: 50,
  })
  const rows = q.data ? toRecords(q.data) : []
  return (
    <datalist id={id}>
      {rows
        .filter((r) => r[dimension] !== '' && r[dimension] != null)
        .map((r) => (
          <option key={String(r[dimension])} value={String(r[dimension])}>
            {t('{dimensionValueLabel} · {count} visitors', {
              dimensionValueLabel: dimensionValueLabel(dimension, r[dimension]),
              count: formatCount(Number(r.visitors ?? 0)),
            })}
          </option>
        ))}
    </datalist>
  )
}
