import { useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useRef, useState } from 'react'
import { Aside, FactList, FormPage, Group, Row, Value } from '@/components/settings/page'
import { type DirtyGroup, GroupSaveActions, useDirtyGroup } from '@/components/settings/save-bar'
import { Banner } from '@/components/ui/banner'
import { CheckRow, Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { SwitchRow } from '@/components/ui/switch'
import { toast } from '@/components/ui/toast'
import { t } from '@/lib/i18n'
import {
  errorText,
  holds,
  type MeOrg,
  type Policy,
  updatePolicy,
  useMe,
  useMembers,
  usePolicy,
} from './api'
import { NoOrgAccess, useOrg } from './org-common'

// ── Security policies (T2, settings.md §7) ───────────────────────────────────────────────────

const LIMITS = {
  session_idle_minutes: [15, 43200],
  session_max_hours: [1, 720],
  token_max_days: [1, 3650],
} as const
type NumberKey = keyof typeof LIMITS
const outOfRange = (k: NumberKey, v: number) =>
  !Number.isInteger(v) || v < LIMITS[k][0] || v > LIMITS[k][1]

export function PoliciesPane() {
  const { org, perms, me, session } = useOrg()
  const policy = usePolicy(org?.id)
  if (me && (!org || !holds(perms, 'members:manage')))
    return <NoOrgAccess pane={t('Security policies')} session={session} />
  if (!org || !policy.data) {
    return (
      <FormPage
        title={t('Security policies')}
        banner={
          policy.isError && (
            <Banner tone="danger">
              {t('Couldn’t load the security policies. {errorText}', {
                errorText: errorText(policy.error),
              })}
              <button type="button" className="link" onClick={() => void policy.refetch()}>
                {t('Try again')}
              </button>
            </Banner>
          )
        }
      >
        {!policy.isError &&
          [t('Sign-in'), t('Tokens'), t('AI and MCP')].map((item) => (
            <Group key={item} title={item}>
              <Row label="">
                <Skeleton className="h-4 w-full" />
              </Row>
            </Group>
          ))}
      </FormPage>
    )
  }
  return <PolicyForm org={org} saved={policy.data} />
}

/** One form group of the policies; its save PUTs the whole policy with this group's fields. */
function usePolicyGroup<K extends keyof Policy>(
  name: string,
  keys: K[],
  saved: Policy,
  persist: (fields: Partial<Policy>) => Promise<boolean>,
) {
  const pick = (p: Policy) => Object.fromEntries(keys.map((k) => [k, p[k]])) as Pick<Policy, K>
  const [form, setForm] = useState(() => pick(saved))
  const [saving, setSaving] = useState(false)
  const set = (p: Partial<Pick<Policy, K>>) => setForm((f) => ({ ...f, ...p }))
  const group = useDirtyGroup(name, {
    dirty: keys.some((k) => JSON.stringify(form[k]) !== JSON.stringify(saved[k])), // arrays by value
    invalid: keys.some(
      (k) => k in LIMITS && outOfRange(k as NumberKey, form[k] as unknown as number),
    ),
    saving,
    onSave: async () => {
      setSaving(true)
      await persist(form)
      setSaving(false)
    },
    onDiscard: () => setForm(pick(saved)),
  })
  return { form, set, group }
}

function NumberRow({
  id,
  label,
  description,
  unit,
  field,
  value,
  onChange,
  readOnly,
}: {
  id: string
  label: string
  description?: string
  unit: string
  field: NumberKey
  value: number
  onChange: (v: number) => void
  readOnly: boolean
}) {
  const [min, max] = LIMITS[field]
  const bad = outOfRange(field, value)
  return (
    <Row
      label={label}
      htmlFor={readOnly ? undefined : id}
      description={
        bad && !readOnly ? (
          <span id={`${id}-err`} className="text-danger">
            {t('Enter a whole number from {min} to {max}.', { min, max })}
          </span>
        ) : (
          description
        )
      }
    >
      {readOnly ? (
        <Value>
          {value} {unit}
        </Value>
      ) : (
        <span className="flex shrink-0 items-center gap-2">
          <Input
            id={id}
            type="number"
            inputMode="numeric"
            min={min}
            max={max}
            step={1}
            value={Number.isNaN(value) ? '' : value}
            onChange={(e) => onChange(e.target.value === '' ? Number.NaN : Number(e.target.value))}
            aria-invalid={bad || undefined}
            aria-describedby={bad ? `${id}-err` : undefined}
            className="w-24 text-right tabular-nums"
          />
          <span className="w-16 text-callout text-fg-muted">{unit}</span>
        </span>
      )}
    </Row>
  )
}

function PolicySwitch({
  id,
  label,
  description,
  checked,
  onChange,
  readOnly,
}: {
  id: string
  label: string
  description?: string
  checked: boolean
  onChange: (v: boolean) => void
  readOnly: boolean
}) {
  return readOnly ? (
    <Row label={label} description={description}>
      <Value>{checked ? t('On') : t('Off')}</Value>
    </Row>
  ) : (
    <SwitchRow
      id={id}
      label={label}
      description={description}
      checked={checked}
      onChange={onChange}
    />
  )
}

function PolicyForm({ org, saved }: { org: MeOrg; saved: Policy }) {
  const qc = useQueryClient()
  const me = useMe().data
  const canEdit = holds(org.permissions, 'security:manage')
  const readOnly = !canEdit
  const members = useMembers(holds(org.permissions, 'members:read') ? org.id : undefined)
  const [error, setError] = useState<string>()
  const key = ['org', org.id, 'policies']
  // Saves run one after another, each on the latest stored policy (Save all → no lost fields).
  const queue = useRef<Promise<unknown>>(Promise.resolve())
  const persist = (fields: Partial<Policy>) => {
    const run = queue.current.then(async () => {
      setError(undefined)
      try {
        const cur = qc.getQueryData<Policy>(key) ?? saved
        qc.setQueryData(key, await updatePolicy(org.id, { ...cur, ...fields }))
        toast({ title: t('Changes saved'), tone: 'success' })
        return true
      } catch (e) {
        setError(errorText(e))
        return false
      }
    })
    queue.current = run
    return run
  }
  const signIn = usePolicyGroup(
    t('Sign-in'),
    ['mfa_required', 'session_idle_minutes', 'session_max_hours'],
    saved,
    persist,
  )
  const tokens = usePolicyGroup(
    t('Tokens'),
    ['token_max_days', 'allow_non_expiring_tokens'],
    saved,
    persist,
  )
  const ai = usePolicyGroup(
    t('AI and MCP'),
    ['mcp_enabled', 'mcp_scope_ceiling', 'mcp_deny_classes'],
    saved,
    persist,
  )
  const active = (members.data ?? []).filter((m) => !m.disabled)
  const without = active.filter((m) => !m.mfa)
  const selfWithout = me?.user && !me.user.totp && !me.user.passkeys

  const actions = (g: DirtyGroup) => canEdit && <GroupSaveActions group={g} />

  return (
    <FormPage
      title={t('Security policies')}
      lede={t('Changes apply to each member’s next request.')}
      readOnly={readOnly}
      banner={error && <Banner tone="danger">{error}</Banner>}
      aside={
        members.data && (
          <Aside title={t('Who is affected')}>
            <FactList
              facts={[
                { label: t('Members'), value: active.length },
                { label: t('With 2-step verification'), value: active.length - without.length },
                { label: t('Without 2-step verification'), value: without.length },
              ]}
            />
            <p className="text-callout text-fg-muted">
              <Link to="/settings/$pane" params={{ pane: 'members' }} className="link">
                {t('See members')}
              </Link>
            </p>
          </Aside>
        )
      }
    >
      <Group title={t('Sign-in')}>
        <PolicySwitch
          id="policy-mfa"
          label={t('Require 2-step verification')}
          description={t(
            'Members need a passkey or an authenticator app. Their API tokens stop working until they set one up.',
          )}
          checked={signIn.form.mfa_required}
          onChange={(v) => signIn.set({ mfa_required: v })}
          readOnly={readOnly}
        />
        {signIn.form.mfa_required && !saved.mfa_required && selfWithout && (
          <div className="border-t px-(--card-p) py-3">
            <Banner tone="warning">
              {t(
                'You have no second factor yourself. Set one up under Sign-in & security first, or you lose access when you save.',
              )}
            </Banner>
          </div>
        )}
        <NumberRow
          id="policy-idle"
          field="session_idle_minutes"
          label={t('Sign out after inactivity')}
          description={t('For this organization only.')}
          unit={t('minutes')}
          value={signIn.form.session_idle_minutes}
          onChange={(v) => signIn.set({ session_idle_minutes: v })}
          readOnly={readOnly}
        />
        <NumberRow
          id="policy-max"
          field="session_max_hours"
          label={t('Sign in again after')}
          description={t('Even when active.')}
          unit={t('hours')}
          value={signIn.form.session_max_hours}
          onChange={(v) => signIn.set({ session_max_hours: v })}
          readOnly={readOnly}
        />
        {actions(signIn.group)}
      </Group>
      <Group title={t('Tokens')}>
        <NumberRow
          id="policy-token-days"
          field="token_max_days"
          label={t('Longest token lifetime')}
          unit={t('days')}
          value={tokens.form.token_max_days}
          onChange={(v) => tokens.set({ token_max_days: v })}
          readOnly={readOnly}
        />
        <PolicySwitch
          id="policy-never"
          label={t('Allow tokens that never expire')}
          checked={tokens.form.allow_non_expiring_tokens}
          onChange={(v) => tokens.set({ allow_non_expiring_tokens: v })}
          readOnly={readOnly}
        />
        {actions(tokens.group)}
      </Group>
      <Group title={t('AI and MCP')}>
        <PolicySwitch
          id="policy-mcp"
          label={t('Allow MCP connections')}
          description={t(
            'AI assistants like Claude can connect, with a member’s consent or an API token. Off: no MCP access at all.',
          )}
          checked={ai.form.mcp_enabled}
          onChange={(v) => ai.set({ mcp_enabled: v })}
          readOnly={readOnly}
        />
        <McpCeiling
          value={ai.form.mcp_scope_ceiling ?? []}
          onChange={(mcp_scope_ceiling) => ai.set({ mcp_scope_ceiling })}
          readOnly={readOnly}
        />
        <McpDenyClasses
          value={ai.form.mcp_deny_classes ?? []}
          onChange={(mcp_deny_classes) => ai.set({ mcp_deny_classes })}
          readOnly={readOnly}
        />
        {actions(ai.group)}
      </Group>
    </FormPage>
  )
}

/** Areas of the MCP scope ceiling in the order shown; a tick adds the area's permissions, untick removes them. */
const MCP_AREAS = [
  { id: 'reports', perms: ['stats:read'] },
  { id: 'visitors', perms: ['visits:read'] },
  { id: 'config', perms: ['config:write'] },
  { id: 'sites', perms: ['sites:create', 'sites:manage'] },
  { id: 'delete', perms: ['sites:delete'] },
  { id: 'alerts', perms: ['alerts:write'] },
  { id: 'org', perms: ['members:read', 'audit:read'] },
  { id: 'invite', perms: ['members:invite'] },
] as const
const MCP_ORDER: string[] = MCP_AREAS.flatMap((a) => a.perms)

/** The org's MCP scope ceiling as one tick per area. Visitor data includes reports (visits:read covers stats:read). */
function McpCeiling({
  value,
  onChange,
  readOnly,
}: {
  value: string[]
  onChange: (v: string[]) => void
  readOnly: boolean
}) {
  const text: Record<(typeof MCP_AREAS)[number]['id'], [string, string]> = {
    reports: [t('Reports'), t('Aggregated reports, goals, funnels and insights.')],
    visitors: [
      t('Visitor data'),
      t('Visits log, visitor profiles and recordings. They reach the AI provider of the client.'),
    ],
    config: [t('Configuration'), t('Goals, funnels, segments, dashboards and annotations.')],
    sites: [t('Set up websites and apps'), t('Add websites and apps and change their settings.')],
    delete: [
      t('Delete websites and apps'),
      t(
        'Move websites and apps to the trash (restorable for 30 days), always after an approval in adnek.',
      ),
    ],
    alerts: [t('Alerts & webhooks'), t('Alerts, scheduled reports and webhooks send data out.')],
    org: [t('Organization state'), t('Members and the audit log.')],
    invite: [
      t('Invite members'),
      t(
        'Ask for people to be invited, always after an approval in adnek, which then sends the email.',
      ),
    ],
  }
  const has = (p: string) =>
    value.includes(p) || (p === 'stats:read' && value.includes('visits:read'))
  const set = (perms: readonly string[], on: boolean) => {
    const next = on ? [...value, ...perms] : value.filter((p) => !perms.includes(p))
    const rank = (p: string) => (MCP_ORDER.includes(p) ? MCP_ORDER.indexOf(p) : MCP_ORDER.length)
    onChange([...new Set(next)].sort((a, b) => rank(a) - rank(b)))
  }
  const label = t('What AI clients may do')
  const description = t(
    'The most any MCP connection may do, through a member’s consent or an API token. Consents and tokens can only narrow it.',
  )
  if (readOnly) {
    const on = MCP_AREAS.filter((a) => a.perms.every(has)).map((a) => text[a.id][0])
    return (
      <Row label={label} description={description}>
        <Value>{on.length ? on.join(', ') : t('Nothing')}</Value>
      </Row>
    )
  }
  return (
    <Row label={label} description={description} stacked>
      <div className="flex flex-col">
        {MCP_AREAS.map((a) => (
          <CheckRow
            key={a.id}
            id={`policy-mcp-${a.id}`}
            label={text[a.id][0]}
            description={text[a.id][1]}
            checked={a.perms.every(has)}
            disabled={a.id === 'reports' && value.includes('visits:read')}
            onChange={(on) =>
              set(a.id === 'visitors' && on ? ['stats:read', ...a.perms] : a.perms, on)
            }
          />
        ))}
      </div>
    </Row>
  )
}

/** Data classes the org can keep from every MCP client (mcp_deny_classes); visitor data is the ceiling's tick. */
const MCP_DENY = ['commerce', 'error_text'] as const

/** The org's denied data classes as one tick per class: ticked = no AI client reads it. */
function McpDenyClasses({
  value,
  onChange,
  readOnly,
}: {
  value: string[]
  onChange: (v: string[]) => void
  readOnly: boolean
}) {
  const text: Record<(typeof MCP_DENY)[number], [string, string]> = {
    commerce: [t('Commerce data'), t('Orders, revenue, refunds, products and subscriptions.')],
    error_text: [t('Error texts'), t('Error messages, stack traces, error types and routes.')],
  }
  const label = t('Keep from AI clients')
  const description = t(
    'These data stay out of every MCP connection, even reports that include them. API tokens can keep more out.',
  )
  if (readOnly) {
    const on = MCP_DENY.filter((c) => value.includes(c)).map((c) => text[c][0])
    return (
      <Row label={label} description={description}>
        <Value>{on.length ? on.join(', ') : t('Nothing')}</Value>
      </Row>
    )
  }
  return (
    <Row label={label} description={description} stacked>
      <div className="flex flex-col">
        {MCP_DENY.map((c) => (
          <CheckRow
            key={c}
            id={`policy-mcp-deny-${c}`}
            label={text[c][0]}
            description={text[c][1]}
            checked={value.includes(c)}
            onChange={(on) =>
              onChange(on ? [...new Set([...value, c])].sort() : value.filter((v) => v !== c))
            }
          />
        ))}
      </div>
    </Row>
  )
}
