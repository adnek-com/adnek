import { Plus, X } from 'lucide-react'
import { useId } from 'react'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Select } from '@/components/ui/select'
import { t } from '@/lib/i18n'
import { PROP_KEY } from '../tracking/tracking-api'

export type ConditionOp = 'eq' | 'neq' | 'contains' | 'starts_with'
export interface PropCondition {
  key: string
  op: ConditionOp
  value: string
}

export const MAX_CONDITIONS = 5

export const CONDITION_OPS: { value: ConditionOp; label: string }[] = [
  { value: 'eq', label: t('is') },
  { value: 'neq', label: t('is not') },
  { value: 'contains', label: t('contains') },
  { value: 'starts_with', label: t('starts with') },
]

/** "plan is pro · src contains ad" — the conditions in words. */
export const conditionsSummary = (cs: PropCondition[] | undefined) =>
  (cs ?? [])
    .map((c) => `${c.key} ${CONDITION_OPS.find((o) => o.value === c.op)?.label ?? c.op} ${c.value}`)
    .join(' · ')

/** Client mirror of the API's condition rules: the first problem, or undefined. */
export function conditionsError(cs: PropCondition[]): string | undefined {
  for (const c of cs) {
    if (!PROP_KEY.test(c.key.trim()))
      return t('Property keys use letters, digits, _ . or - (at most 64).')
    if (!c.value) return t('Enter a value for every condition.')
    if ([...c.value].length > 512) return t('Use at most 512 characters.')
  }
  return undefined
}

/** Conditions as the API takes them: keys trimmed. */
export const cleanConditions = (cs: PropCondition[]) => cs.map((c) => ({ ...c, key: c.key.trim() }))

/**
 * The property conditions of an event goal or funnel step: rows of key · operator · value with ✕, and "Add
 * condition" (at most 5). `keys` are suggested for the key (the event's properties of the last 30 days).
 */
export function PropConditions({
  conditions,
  onChange,
  keys,
  label,
  error,
}: {
  conditions: PropCondition[]
  onChange: (c: PropCondition[]) => void
  keys: string[]
  /** Names the group for screen readers, e.g. "Step 2 conditions". */
  label: string
  error?: string
}) {
  const id = useId()
  const set = (i: number, p: Partial<PropCondition>) =>
    onChange(conditions.map((c, j) => (j === i ? { ...c, ...p } : c)))
  return (
    <fieldset aria-label={label} className="flex min-w-0 flex-col gap-2">
      {conditions.map((c, i) => (
        <div
          // biome-ignore lint/suspicious/noArrayIndexKey: rows have no identity; order is the identity.
          key={i}
          className="grid grid-cols-[minmax(0,1fr)_minmax(0,8rem)_minmax(0,1fr)_auto] items-center gap-2"
        >
          <Input
            aria-label={t('Property {n}', { n: i + 1 })}
            aria-invalid={error ? true : undefined}
            value={c.key}
            maxLength={64}
            list={`${id}-keys`}
            autoComplete="off"
            spellCheck={false}
            placeholder={t('e.g. {example}', { example: 'plan' })}
            className="font-mono placeholder:font-sans"
            onChange={(e) => set(i, { key: e.target.value })}
          />
          <Select
            aria-label={t('Condition {n} operator', { n: i + 1 })}
            value={c.op}
            onValueChange={(v) => set(i, { op: v as ConditionOp })}
            options={CONDITION_OPS}
          />
          <Input
            aria-label={t('Condition {n} value', { n: i + 1 })}
            aria-invalid={error ? true : undefined}
            value={c.value}
            maxLength={512}
            autoComplete="off"
            spellCheck={false}
            placeholder={t('e.g. {example}', { example: 'pro' })}
            className="font-mono placeholder:font-sans"
            onChange={(e) => set(i, { value: e.target.value })}
          />
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label={t('Remove condition {n}', { n: i + 1 })}
            onClick={() => onChange(conditions.filter((_, j) => j !== i))}
          >
            <X aria-hidden="true" />
          </Button>
        </div>
      ))}
      {error && (
        <p role="alert" className="text-callout text-danger">
          {error}
        </p>
      )}
      {conditions.length < MAX_CONDITIONS && (
        <Button
          variant="ghost"
          size="sm"
          className="-ml-2 self-start"
          onClick={() => onChange([...conditions, { key: '', op: 'eq', value: '' }])}
        >
          <Plus aria-hidden="true" />
          {conditions.length ? t('Add condition') : t('Only when a property matches…')}
        </Button>
      )}
      <datalist id={`${id}-keys`}>
        {keys.map((k) => (
          <option key={k} value={k} />
        ))}
      </datalist>
    </fieldset>
  )
}
