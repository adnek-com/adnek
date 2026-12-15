import { Check, Minus } from 'lucide-react'
import { useId } from 'react'
import { Field } from '@/components/ui/input'
import { Select } from '@/components/ui/select'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { canAssign, PERMISSION_LABELS, type RoleInfo, roleLabel } from './api'

/** §3.1 texts, translated at call time. They win over GET /roles, whose texts are English only. */
const fallback = (): Record<string, string> => ({
  owner: t(
    'Everything, including security settings, billing and deleting the organization. Every organization has at least one owner.',
  ),
  admin: t(
    'Manages websites, apps, members, service accounts and integrations. Cannot change security settings or delete the organization.',
  ),
  analyst: t(
    'Sees all reports of all websites and apps and builds goals, funnels, segments, dashboards and alerts. Cannot change tracking settings or members.',
  ),
  viewer: t(
    'Sees all reports and dashboards of all websites and apps. Can save personal segments and dashboards.',
  ),
  member: t(
    'Belongs to the organization but only sees the websites and apps that are shared with them.',
  ),
  billing: t('Manages plan, invoices and payment details. Sees no analytics data.'),
  site_admin: t(
    'For this website or app: everything an Analyst can do, plus tracking settings, exclusions and visitor-level data.',
  ),
  site_analyst: t(
    'For this website or app: sees all reports and builds goals, funnels, segments, dashboards and alerts.',
  ),
  site_viewer: t('For this website or app: sees all reports and dashboards.'),
})

/** US spelling in the UI (§8); the API texts use "organisation". */
const us = (s: string) => s.replace(/organis/g, 'organiz')

/**
 * Role picker: radio cards with the plain-language description, a reason on roles
 * the actor cannot assign (authz.CanAssign: never above one's own role), and a "what can they do"
 * list for the selected role generated from GET /roles. Native radios: one Tab stop, arrows move.
 */
export function RolePicker({
  roles,
  options,
  value,
  onChange,
  actorPerms,
  legend = t('Role'),
  locked,
}: {
  roles: RoleInfo[] | undefined
  options: readonly string[]
  value: string
  onChange: (role: string) => void
  actorPerms: readonly string[]
  legend?: string
  /** Roles that cannot be chosen for another reason, with that reason. */
  locked?: Record<string, string>
}) {
  const id = useId()
  const byId = new Map((roles ?? []).map((r) => [r.id, r]))
  const selected = byId.get(value)
  const reason = (role: string): string | undefined => {
    if (locked?.[role]) return locked[role]
    if (!roles) return undefined
    if (canAssign(byId.get(role), actorPerms)) return undefined
    return role === 'owner'
      ? t('Only owners can make someone an owner.')
      : t('You can assign roles up to your own.')
  }
  const notable = Object.keys(PERMISSION_LABELS).filter((p) => p !== 'org:read')
  return (
    <fieldset className="flex min-w-0 flex-col gap-2">
      <legend className="mb-2 text-headline text-fg">{legend}</legend>
      {options.map((role) => {
        const why = reason(role)
        const desc = roleDescription(role, roles)
        return (
          <label
            key={role}
            className={cn(
              'flex min-h-11 cursor-pointer items-start gap-3 rounded-md border px-3 py-2.5',
              'has-checked:border-primary has-checked:bg-selected has-focus-visible:outline-2 has-focus-visible:outline-offset-2 has-focus-visible:outline-ring',
              why && 'cursor-not-allowed opacity-60',
            )}
          >
            <input
              type="radio"
              name={id}
              value={role}
              checked={value === role}
              disabled={!!why}
              onChange={() => onChange(role)}
              aria-labelledby={`${id}-${role}-name`}
              aria-describedby={`${id}-${role}`}
              className="mt-1 size-4 shrink-0 accent-(--primary) focus-visible:outline-none"
            />
            <span className="flex min-w-0 flex-col">
              <span id={`${id}-${role}-name`} className="text-body font-medium text-fg">
                {roleLabel(role)}
              </span>
              <span id={`${id}-${role}`} className="text-callout text-fg-muted">
                {desc}
                {why && <span className="mt-0.5 block text-fg">{why}</span>}
              </span>
            </span>
          </label>
        )
      })}
      {selected && (
        <details className="group mt-1 text-callout">
          <summary className="hit-area inline-flex cursor-pointer items-center rounded-sm font-medium text-fg underline decoration-border-input underline-offset-[3px] hover:decoration-fg">
            {roleLabel(selected.id).toLowerCase().startsWith('a')
              ? t('What can an {role} do?', { role: roleLabel(selected.id) })
              : t('What can a {role} do?', { role: roleLabel(selected.id) })}
          </summary>
          <ul className="mt-2 grid gap-1">
            {notable.map((p) => {
              const has = selected.permissions.includes(p)
              const addOn = selected.visitor_data_adds.includes(p)
              return (
                <li key={p} className={cn('flex gap-2', has ? 'text-fg' : 'text-fg-subtle')}>
                  {has || addOn ? (
                    <Check aria-hidden="true" className="mt-0.5 size-3.5 shrink-0 text-success" />
                  ) : (
                    <Minus aria-hidden="true" className="mt-0.5 size-3.5 shrink-0" />
                  )}
                  <span>
                    <span className="sr-only">
                      {has ? t('Can: ') : addOn ? t('Can, with visitor data: ') : t('Cannot: ')}
                    </span>
                    {PERMISSION_LABELS[p]}
                    {addOn && <span className="text-fg-muted"> {t('(with visitor data)')}</span>}
                  </span>
                </li>
              )
            })}
          </ul>
        </details>
      )}
    </fieldset>
  )
}

/** Plain-language description of a role (GET /roles, else the §3.1 text). */
export const roleDescription = (role: string, roles?: RoleInfo[]) =>
  fallback()[role] || us(roles?.find((r) => r.id === role)?.description || '')

/**
 * Role pop-up for dialogs (settings.md §5.4) with the chosen role's description below. Roles above
 * the actor (authz.CanAssign) are listed but disabled.
 */
export function RoleSelect({
  roles,
  options,
  value,
  onChange,
  actorPerms,
  label = t('Role'),
}: {
  roles: RoleInfo[] | undefined
  options: readonly string[]
  value: string
  onChange: (role: string) => void
  actorPerms: readonly string[]
  label?: string
}) {
  return (
    <Field label={label} helper={roleDescription(value, roles)}>
      <Select
        value={value}
        onValueChange={onChange}
        options={options.map((r) => ({
          value: r,
          label: roleLabel(r),
          disabled:
            !!roles &&
            !canAssign(
              roles.find((x) => x.id === r),
              actorPerms,
            ),
        }))}
      />
    </Field>
  )
}
