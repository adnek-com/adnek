import { AlertTriangle } from 'lucide-react'
import { type FormEvent, useId, useRef, useState } from 'react'
import { ShowOnce } from '@/components/settings/show-once'
import { Badge } from '@/components/ui/badge'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/input'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { type Site, useSites } from '@/lib/api/client'
import { lower, t, tr } from '@/lib/i18n'
import { type CreatedToken, errorText, holds, type NewToken, TOKEN_SCOPES, type Token } from './api'
import { CheckRow, formatDate, RelTime } from './common'
import { ReauthGate } from './reauth-dialog'

export interface TokenOwnerOrg {
  id: number
  name: string
  /** What the token's owner holds in this org; scopes are offered only within it (§6.3). */
  perms: readonly string[]
  maxDays?: number
  allowNever?: boolean
}

const DAY = 86_400_000

/**
 * Create-token dialog: name, organization (personal tokens in ≥ 2 orgs), access in
 * plain language, sites (all / selected), expiry. On success the secret is shown once.
 */
export function CreateTokenDialog({
  open,
  onOpenChange,
  title,
  description,
  orgs,
  create,
  focusAfter,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: string
  description?: string
  orgs: TokenOwnerOrg[]
  create: (orgId: number, item: NewToken) => Promise<CreatedToken>
  /** §5.2 after create: the element to focus (the new row) instead of the invoker. */
  focusAfter?: (item: CreatedToken) => HTMLElement | null | undefined
}) {
  const [created, setCreated] = useState<CreatedToken>()
  const last = useRef<CreatedToken>(undefined)
  const close = () => {
    setCreated(undefined)
    onOpenChange(false)
  }
  return (
    <Dialog
      open={open}
      // The secret exists only in this dialog: ShowOnce closes it (asking first if never copied).
      onOpenChange={(o) => (o ? onOpenChange(true) : !created && close())}
    >
      <DialogContent
        size="md"
        fullScreen
        hideClose={!!created}
        onCloseAutoFocus={(e) => {
          const el = last.current && focusAfter?.(last.current)
          last.current = undefined
          if (!el) return
          e.preventDefault()
          el.focus()
        }}
      >
        {created ? (
          <ShowOnceSecret token={created} onDone={close} />
        ) : (
          <ReauthGate>
            <TokenForm
              title={title}
              description={description}
              orgs={orgs}
              onCancel={close}
              create={async (org, item) => {
                const c = await create(org, item)
                last.current = c
                setCreated(c)
              }}
            />
          </ReauthGate>
        )}
      </DialogContent>
    </Dialog>
  )
}

/** Step 2 of token creation (settings.md §5.5): the secret, once. */
export function ShowOnceSecret({
  token,
  onDone,
}: {
  token: Pick<CreatedToken, 'token' | 'name'> & Partial<Pick<CreatedToken, 'scopes' | 'expires_at'>>
  onDone: () => void
}) {
  return (
    <ShowOnce
      secret={token.token}
      step={2}
      stepCount={2}
      description={t('“{name}” can {scopeSummary}, {value}.', {
        name: token.name,
        scopeSummary: lower(scopeSummary(token.scopes ?? [])),
        value: token.expires_at ? `until ${formatDate(token.expires_at)}` : 'with no expiry',
      })}
      usage={
        <>
          {t('Use it as')}{' '}
          <code className="font-mono">Authorization: Bearer {token.token.slice(0, 4)}…</code>{' '}
          {t('or paste it into your MCP client.')}
        </>
      }
      onDone={onDone}
    />
  )
}

/** Step 1 of token creation (also step 2 of "Create service account"). */
export function TokenForm({
  title,
  description,
  orgs,
  onCancel,
  create,
  step = 1,
  stepCount = 2,
}: {
  title: string
  description?: string
  orgs: TokenOwnerOrg[]
  onCancel: () => void
  create: (org: number, item: NewToken) => Promise<void>
  step?: number
  stepCount?: number
}) {
  const id = useId()
  const sites = useSites()
  const [orgId, setOrgId] = useState(orgs[0]?.id ?? 0)
  const org = orgs.find((o) => o.id === orgId) ?? orgs[0]
  const offered = TOKEN_SCOPES.filter((s) => org && holds(org.perms, s.scope))
  const [name, setName] = useState('')
  const [scopes, setScopes] = useState<string[]>(() =>
    offered.some((s) => s.scope === 'stats:read') ? ['stats:read'] : [],
  )
  const [siteMode, setSiteMode] = useState<'all' | 'selected'>('all')
  const [siteIds, setSiteIds] = useState<number[]>([])
  const max = org?.maxDays ?? 365
  const expiryOptions = [
    ...[30, 90, 365].filter((d) => d <= max),
    ...(![30, 90, 365].includes(max) && max < 3650 ? [max] : []),
  ]
  const [expiry, setExpiry] = useState(String(Math.min(90, max)))
  const [tried, setTried] = useState(false)
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const orgSites: Site[] = (sites.data ?? []).filter((s) => s.org_id === org?.id)

  const errors = {
    name: !name.trim() ? t('Name the token, e.g. “CI deploys”.') : undefined,
    scopes: scopes.length === 0 ? t('Choose at least one kind of access.') : undefined,
    sites:
      siteMode === 'selected' && siteIds.length === 0
        ? t('Choose at least one website or app.')
        : undefined,
  }
  const shown: Partial<typeof errors> = tried ? errors : {}

  async function submit(e: FormEvent) {
    e.preventDefault()
    setTried(true)
    if (!org || errors.name || errors.scopes || errors.sites) return
    setBusy(true)
    setError(undefined)
    try {
      await create(org.id, {
        name: name.trim(),
        scopes,
        site_ids: siteMode === 'selected' ? siteIds : undefined,
        ...(expiry === 'never' ? { never_expires: true } : { expires_in_days: Number(expiry) }),
      })
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }

  const toggle = <T,>(list: T[], v: T, on: boolean) =>
    on ? [...list, v] : list.filter((x) => x !== v)
  const expiresOn = (days: number) => formatDate(new Date(Date.now() + days * DAY).toISOString())

  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-5">
      <DialogHeader step={step} stepCount={stepCount}>
        <DialogTitle>{title}</DialogTitle>
        {description && <DialogDescription>{description}</DialogDescription>}
      </DialogHeader>
      {error && <Banner tone="danger">{error}</Banner>}
      <Field label={t('Name')} error={shown.name} helper={t('Say where it is used.')}>
        <Input
          value={name}
          onChange={(e) => setName(e.target.value)}
          maxLength={100}
          autoComplete="off"
          autoFocus
        />
      </Field>
      {orgs.length > 1 && (
        <Field label={t('Organization')}>
          <Select
            value={String(orgId)}
            onValueChange={(v) => {
              setOrgId(Number(v))
              setSiteIds([])
            }}
            options={orgs.map((o) => ({ value: String(o.id), label: o.name }))}
          />
        </Field>
      )}
      <fieldset aria-describedby={shown.scopes ? `${id}-scopes-err` : undefined}>
        <legend className="text-headline text-fg">{t('Access')}</legend>
        <p className="text-callout text-fg-muted">
          {t(
            'Only access the owner has is offered. It is checked again on every use, so a later role change narrows the token too.',
          )}
        </p>
        {offered.map((s) => (
          <CheckRow
            key={s.scope}
            id={`${id}-${s.scope}`}
            label={
              <>
                {s.label}
                {'warning' in s && (
                  <AlertTriangle
                    aria-label={t('Personal data')}
                    className="ml-1.5 inline size-3.5 text-warning-subtle-fg"
                  />
                )}
              </>
            }
            description={s.description}
            checked={scopes.includes(s.scope)}
            onChange={(on) => setScopes((l) => toggle(l, s.scope, on))}
          />
        ))}
        {shown.scopes && (
          <p id={`${id}-scopes-err`} role="alert" className="text-callout text-danger">
            {shown.scopes}
          </p>
        )}
      </fieldset>
      <fieldset className="flex flex-col gap-2">
        <legend className="mb-2 text-headline text-fg">{t('Websites and apps')}</legend>
        <SegmentedControl
          label={t('Websites and apps')}
          value={siteMode}
          onValueChange={setSiteMode}
          options={[
            { value: 'all', label: t('All websites and apps') },
            { value: 'selected', label: t('Selected websites and apps') },
          ]}
        />
        {siteMode === 'selected' && (
          <div aria-describedby={shown.sites ? `${id}-sites-err` : undefined}>
            {orgSites.length === 0 && (
              <p className="text-callout text-fg-muted">
                {t('This organization has no websites or apps yet.')}
              </p>
            )}
            {orgSites.map((s) => (
              <CheckRow
                key={s.id}
                id={`${id}-site-${s.id}`}
                label={s.name}
                description={s.domain}
                checked={siteIds.includes(s.id)}
                onChange={(on) => setSiteIds((l) => toggle(l, s.id, on))}
              />
            ))}
            {shown.sites && (
              <p id={`${id}-sites-err`} role="alert" className="text-callout text-danger">
                {shown.sites}
              </p>
            )}
          </div>
        )}
      </fieldset>
      <Field
        label={t('Expires')}
        helper={
          expiry === 'never'
            ? t('Never expires. Revoke it when it is no longer needed.')
            : t('On {expiresOn}. You’ll be reminded a week before.', {
                expiresOn: expiresOn(Number(expiry)),
              })
        }
      >
        <Select
          value={expiry}
          onValueChange={setExpiry}
          options={[
            ...expiryOptions.map((d) => ({
              value: String(d),
              label: d === 365 ? t('1 year') : `${d} days`,
            })),
            ...(org?.allowNever ? [{ value: 'never', label: t('Never') }] : []),
          ]}
        />
      </Field>
      <DialogFooter>
        <Button onClick={onCancel}>{t('Cancel')}</Button>
        <Button type="submit" variant="primary" loading={busy}>
          {t('Create token')}
        </Button>
      </DialogFooter>
    </form>
  )
}

/**
 * Token rows: name + prefix…last4, access, sites, last used, expiry; Revoke asks `onRevoke`, which
 * confirms as a step of the surrounding sheet (one modal at a time, settings.md §5.2). The button
 * carries `data-token-id` so the caller can return focus to it.
 */
export function TokenList({
  tokens,
  onRevoke,
  orgName,
  empty,
}: {
  tokens: Token[]
  onRevoke: (item: Token) => void
  orgName?: (orgId: number) => string | undefined
  empty: string
}) {
  if (tokens.length === 0) {
    return <p className="px-(--card-p) py-3 text-callout text-fg-muted">{empty}</p>
  }
  return (
    <ul>
      {tokens.map((item) => {
        const left = item.expires_at ? (Date.parse(item.expires_at) - Date.now()) / DAY : Infinity
        return (
          <li
            key={item.id}
            className="flex min-h-11 flex-wrap items-center gap-x-6 gap-y-1 border-t px-(--card-p) py-2.5 first:border-t-0"
          >
            <div className="flex min-w-0 flex-1 basis-56 flex-col">
              <span className="flex flex-wrap items-center gap-2 text-body font-medium text-fg">
                {item.name}
                {item.legacy && <Badge variant="warning">{t('Legacy')}</Badge>}
                {left < 0 ? (
                  <Badge variant="danger">{t('Expired')}</Badge>
                ) : left < 7 ? (
                  <Badge variant="warning">{t('Expires soon')}</Badge>
                ) : null}
              </span>
              <span className="text-callout text-fg-muted">
                <span className="font-mono">{item.display}</span>
                {orgName && ` · ${orgName(item.org_id) ?? `Organization ${item.org_id}`}`}
                {' · '}
                {scopeSummary(item.scopes)}
                {' · '}
                {item.site_ids?.length
                  ? t('{count} websites and apps', { count: item.site_ids.length })
                  : t('All websites and apps')}
              </span>
              <span className="text-callout text-fg-muted">
                {tr('Last used {time} ·', {
                  time: <RelTime iso={item.last_used_at} never={t('never')} />,
                })}
                {item.expires_at
                  ? `${left < 0 ? 'expired' : 'expires'} ${formatDate(item.expires_at)}`
                  : t('never expires')}
              </span>
            </div>
            <Button
              size="sm"
              data-token-id={item.id}
              aria-label={t('Revoke {name}', { name: item.name })}
              onClick={() => onRevoke(item)}
            >
              {t('Revoke')}
            </Button>
          </li>
        )
      })}
    </ul>
  )
}

export function scopeSummary(scopes: string[]): string {
  const labels: string[] = TOKEN_SCOPES.filter((s) => scopes.includes(s.scope)).map((s) => s.label)
  const rest = scopes.length - labels.length
  if (rest > 0) labels.push(`${rest} more`)
  return labels.join(', ') || t('No access')
}
