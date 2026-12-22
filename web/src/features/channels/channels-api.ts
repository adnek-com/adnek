import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, unwrap } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import type { components } from '@/lib/api/schema.gen'
import { dimensionValueLabel } from '@/lib/format'
import { t } from '@/lib/i18n'

export type ChannelRule = components['schemas']['ChannelRule']
export type ChannelCondition = ChannelRule['conditions'][number]
export type ChannelField = ChannelCondition['field']
export type ChannelOp = ChannelCondition['op']

/** Limits mirrored from the API (sites.MaxChannelRules …). */
export const MAX_RULES = 50
export const MAX_CONDITIONS = 5
export const MAX_NAME = 64
export const MAX_VALUE = 200

export const FIELDS: { value: ChannelField; label: string; example: string }[] = [
  { value: 'utm_medium', label: t('UTM medium'), example: 'influencer' },
  { value: 'utm_source', label: t('UTM source'), example: 'newsletter' },
  { value: 'utm_campaign', label: t('Campaign'), example: 'spring-sale' },
  { value: 'referrer_host', label: t('Referrer'), example: 'substack.com' },
  { value: 'channel', label: t('Channel'), example: 'social' },
]

export const OPS: { value: ChannelOp; label: string }[] = [
  { value: 'eq', label: t('is') },
  { value: 'neq', label: t('is not') },
  { value: 'contains', label: t('contains') },
  { value: 'starts_with', label: t('starts with') },
  { value: 'ends_with', label: t('ends with') },
]

/** Built-in channel ids a `channel` condition compares with. */
export const CHANNEL_IDS = [
  'direct',
  'search',
  'social',
  'ai_assistant',
  'campaign',
  'email',
  'other_websites',
  'own_websites',
]

/** "UTM medium is influencer · Referrer ends with .substack.com" — a rule's conditions in words. */
export const ruleSummary = (r: ChannelRule) =>
  r.conditions
    .map((c) => {
      const field = FIELDS.find((f) => f.value === c.field)?.label ?? c.field
      const op = OPS.find((o) => o.value === c.op)?.label ?? c.op
      const value = c.field === 'channel' ? dimensionValueLabel('channel', c.value) : c.value
      return `${field} ${op} ${value}`
    })
    .join(' · ')

/** Client mirror of the API's checks: the first problem, or undefined. */
export function ruleError(r: ChannelRule): string | undefined {
  if (!r.name.trim()) return t('Enter a name.')
  if ([...r.name.trim()].length > MAX_NAME)
    return t('Use at most {max} characters.', { max: MAX_NAME })
  if (r.conditions.length === 0) return t('Add at least one condition.')
  for (const c of r.conditions) {
    if (!c.value.trim()) return t('Enter a value for every condition.')
    if ([...c.value.trim()].length > MAX_VALUE)
      return t('Use at most {max} characters.', { max: MAX_VALUE })
  }
  return undefined
}

const key = (orgId: number | undefined) => ['channel-rules', orgId] as const

export function useChannelRules(orgId: number | undefined) {
  return useQuery({
    queryKey: key(orgId),
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/orgs/{id}/channel-rules', { params: { path: { id: orgId as number } } }),
      ),
    enabled: orgId !== undefined,
    select: (d) => d.rules ?? [],
    staleTime: 60_000,
  })
}

/** Replaces the org's whole ordered list (PUT); reports pick it up at once. */
export function useSaveChannelRules(orgId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (rules: ChannelRule[]) =>
      unwrap(
        api.PUT('/api/v1/orgs/{id}/channel-rules', {
          params: { path: { id: orgId } },
          body: { rules },
        }),
      ),
    onSuccess: (d) => {
      qc.setQueryData(key(orgId), d)
      void qc.invalidateQueries({ queryKey: keys.query() })
      void qc.invalidateQueries({ queryKey: ['attribution'] })
    },
  })
}

/** `rules` with the rule at `from` moved to `to`. */
export function moveRule(rules: ChannelRule[], from: number, to: number): ChannelRule[] {
  if (to < 0 || to >= rules.length || from === to) return rules
  const out = [...rules]
  const [r] = out.splice(from, 1)
  out.splice(to, 0, r as ChannelRule)
  return out
}
