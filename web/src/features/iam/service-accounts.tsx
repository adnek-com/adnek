import { useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useId, useRef, useState } from 'react'
import { CollectionPage, DangerButton } from '@/components/settings/page'
import { focusRow, useRowFocus } from '@/components/settings/row-focus'
import { ShowOnce } from '@/components/settings/show-once'
import { Badge } from '@/components/ui/badge'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { DataTable, type DataTableColumn, type SortState } from '@/components/ui/data-table'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Sheet,
  SheetContent,
} from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { CheckRow, Field, Input } from '@/components/ui/input'
import { RelTime } from '@/components/ui/rel-time'
import { Select } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { toast } from '@/components/ui/toast'
import { keys } from '@/lib/api/keys'
import { formatDate } from '@/lib/format'
import { lower, t } from '@/lib/i18n'
import {
  type CreatedToken,
  createServiceAccount,
  createServiceToken,
  deleteServiceAccount,
  errorText,
  holds,
  type MeOrg,
  type RoleInfo,
  revokeServiceToken,
  roleLabel,
  type SaKind,
  type SaRole,
  type ServiceAccount,
  type Token,
  updateServiceAccount,
  useOrgTokens,
  usePolicy,
  useRoles,
  useServiceAccounts,
  useServiceAccountTokens,
} from './api'
import { NoOrgAccess, useOrg, VISITOR_DATA_ROLES } from './org-common'
import { ReauthGate } from './reauth-dialog'
import { RoleSelect } from './role-picker'
import { ShowOnceSecret, scopeSummary, TokenForm, TokenList } from './tokens'

// ── Service accounts ─────────────────────────────────────────────────────────────────────────

const SA_ROLES: SaRole[] = ['admin', 'analyst', 'viewer', 'member']
const SA_KINDS: { value: SaKind; label: string }[] = [
  { value: 'integration', label: t('Integration') },
  { value: 'agent', label: t('Agent') },
  { value: 'ci', label: 'CI' },
]
const kindLabel = (k: string) =>
  SA_KINDS.find((x) => x.value === k)?.label ?? (k === 'legacy' ? t('Legacy') : k)

/** The permissions a service account holds (its role + visitor data), for its token form. */
function saPerms(sa: Pick<ServiceAccount, 'role' | 'visitor_data'>, roles?: RoleInfo[]): string[] {
  const r = roles?.find((x) => x.id === sa.role)
  return r ? [...r.permissions, ...(sa.visitor_data ? r.visitor_data_adds : [])] : []
}

type SaStatus = 'active' | 'disabled'

export function ServiceAccountsPane() {
  const { org, perms, me, session } = useOrg()
  const can = holds(perms, 'service_accounts:manage')
  const canTokens = holds(perms, 'tokens:manage')
  const list = useServiceAccounts(org?.id, can)
  // Token counts and last use come from the org token list (tokens:manage); else the columns go.
  const tokens = useOrgTokens(org?.id, can && canTokens)
  const [status, setStatus] = useState<SaStatus>('active')
  const [query, setQuery] = useState('')
  const [creating, setCreating] = useState(false)
  const [openId, setOpenId] = useState<number>()
  const focus = useRowFocus()
  const [sort, setSort] = useState<SortState>({ id: 'account', desc: false })

  if (me && (!org || !can)) return <NoOrgAccess pane={t('Service accounts')} session={session} />

  const all = list.data ?? []
  const anyDisabled = all.some((s) => s.disabled)
  const needle = query.trim().toLowerCase()
  const rows = all.filter(
    (s) =>
      (!anyDisabled || (status === 'disabled') === s.disabled) &&
      (!needle || `${s.name} ${s.description}`.toLowerCase().includes(needle)),
  )
  const tokensOf = (sa: ServiceAccount) =>
    (tokens.data ?? []).filter((item) => item.service_account_id === sa.id)
  const lastUsed = (sa: ServiceAccount) =>
    tokensOf(sa).reduce<string | null>(
      (max, item) =>
        item.last_used_at && (!max || item.last_used_at > max) ? item.last_used_at : max,
      null,
    )
  const current = all.find((s) => s.id === openId)

  const columns: DataTableColumn<ServiceAccount>[] = [
    {
      id: 'account',
      header: t('Account'),
      kind: 'dimension',
      value: (s) => s.name.toLowerCase(),
      title: (s) => s.name,
      render: (s) => (
        <>
          <span className="flex min-w-0 items-center gap-2 font-medium text-fg">
            <span className="truncate">{s.name}</span>
            {s.kind === 'legacy' && <Badge>{t('Legacy')}</Badge>}
            {s.disabled && <Badge>{t('Disabled')}</Badge>}
          </span>
          <span className="text-callout text-fg-muted max-md:hidden">{s.description}</span>
        </>
      ),
    },
    {
      id: 'kind',
      header: t('Kind'),
      kind: 'metric',
      className: 'w-32 text-left',
      value: (s) => kindLabel(s.kind),
      render: (s) => <span className="font-normal text-fg">{kindLabel(s.kind)}</span>,
    },
    {
      id: 'role',
      header: t('Role'),
      kind: 'metric',
      className: 'w-28 text-left',
      value: (s) => roleLabel(s.role),
      render: (s) => <span className="text-fg">{roleLabel(s.role)}</span>,
    },
    ...(canTokens
      ? ([
          {
            id: 'tokens',
            header: t('Tokens'),
            kind: 'metric',
            className: 'w-20',
            value: (s) => tokensOf(s).length,
          },
          {
            id: 'last',
            header: t('Last used'),
            kind: 'metric',
            className: 'w-32 text-left',
            value: (s) => Date.parse(lastUsed(s) ?? '') || 0,
            render: (s) => <RelTime iso={lastUsed(s)} never={t('Never')} />,
          },
        ] satisfies DataTableColumn<ServiceAccount>[])
      : []),
  ]

  return (
    <CollectionPage<SaStatus>
      title={t('Service accounts')}
      lede={t(
        'Non-human members for CI, integrations and AI agents. They never sign in; they use service tokens.',
      )}
      action={
        <Button
          variant="primary"
          onClick={() => {
            focus.clear()
            setCreating(true)
          }}
        >
          {t('Create service account')}
        </Button>
      }
      search={{
        value: query,
        onChange: setQuery,
        label: t('Find a service account'),
        rows: all.length,
      }}
      filter={
        anyDisabled
          ? {
              value: status,
              onChange: setStatus,
              options: [
                {
                  value: 'active',
                  label: t('Active'),
                  count: all.filter((s) => !s.disabled).length,
                },
                {
                  value: 'disabled',
                  label: t('Disabled'),
                  count: all.filter((s) => s.disabled).length,
                },
              ],
            }
          : undefined
      }
      footnote={t(
        'A service account’s tokens never get more than its role. Disable it to pause every token at once.',
      )}
      sheet={
        org &&
        current && (
          <ServiceAccountSheet
            key={current.id}
            org={org}
            sa={current}
            onClose={() => {
              focus.focus(`sa-${current.id}`)
              setOpenId(undefined)
            }}
            onDeleted={() => {
              focus.mark(`sa-${current.id}`)
              focus.gone()
              setOpenId(undefined)
            }}
            onCloseAutoFocus={focus.restore}
          />
        )
      }
    >
      <DataTable
        caption={t('Service accounts of {name}', { name: org?.name ?? 'the organization' })}
        columns={columns}
        rows={rows}
        rowId={(s) => `sa-${s.id}`}
        sort={sort}
        onSortChange={setSort}
        rowHeight="double"
        chevron
        selectedId={current ? `sa-${current.id}` : undefined}
        onRowActivate={(s) => setOpenId(s.id)}
        listRow={{ secondary: (s) => `${kindLabel(s.kind)} · ${roleLabel(s.role)}` }}
        loading={list.isPending}
        loadingRows={3}
        error={
          list.isError
            ? t('Couldn’t load service accounts. {errorText}', { errorText: errorText(list.error) })
            : undefined
        }
        onRetry={() => void list.refetch()}
        empty={
          all.length ? (
            <EmptyState title={t('No service accounts match')}>
              {t('Clear the search or the filter.')}
            </EmptyState>
          ) : (
            <EmptyState title={t('No service accounts yet')}>
              {t('Create one per integration, so you can revoke them one by one.')}
            </EmptyState>
          )
        }
      />
      {org && creating && (
        <CreateServiceAccountDialog
          org={org}
          onClose={(id) => {
            if (id !== undefined) {
              focus.focus(`sa-${id}`)
              setStatus('active')
              setQuery('')
            }
            setCreating(false)
          }}
          onCloseAutoFocus={focus.restore}
        />
      )}
    </CollectionPage>
  )
}

/**
 * Create service account (settings.md §7): 1 the account → 2 "Create a token" (optional) → 3 the
 * token, shown once. One dialog throughout; step-up happens inside it.
 */
function CreateServiceAccountDialog({
  org,
  onClose,
  onCloseAutoFocus,
}: {
  org: MeOrg
  /** `id`: the created account (its row gets focus). */
  onClose: (id?: number) => void
  onCloseAutoFocus: (e: Event) => void
}) {
  const qc = useQueryClient()
  const roles = useRoles()
  const policy = usePolicy(org.id)
  const id = useId()
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [kind, setKind] = useState<SaKind>('integration')
  const [role, setRole] = useState<string>('viewer')
  const [visitorData, setVisitorData] = useState(false)
  const [tried, setTried] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [sa, setSa] = useState<ServiceAccount>()
  const [token, setToken] = useState<CreatedToken>()

  async function submit(e: FormEvent) {
    e.preventDefault()
    setTried(true)
    if (!name.trim()) return
    setBusy(true)
    setError(undefined)
    try {
      const made = await createServiceAccount(org.id, {
        name: name.trim(),
        description: description.trim() || undefined,
        kind,
        role: role as SaRole,
        visitor_data: VISITOR_DATA_ROLES.includes(role) ? visitorData : undefined,
      })
      await qc.invalidateQueries({ queryKey: keys.org(org.id, 'service-accounts') })
      setSa(made)
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open onOpenChange={(o) => !o && !token && onClose(sa?.id)}>
      <DialogContent size="md" fullScreen hideClose={!!token} onCloseAutoFocus={onCloseAutoFocus}>
        <ReauthGate>
          {sa && token ? (
            <ShowOnce
              secret={token.token}
              step={3}
              stepCount={3}
              description={
                token.expires_at
                  ? t('“{name}” can {scopeSummary} as {name2}, until {date}.', {
                      name: token.name,
                      scopeSummary: lower(scopeSummary(token.scopes)),
                      name2: sa.name,
                      date: formatDate(token.expires_at),
                    })
                  : t('“{name}” can {scopeSummary} as {name2}, with no expiry.', {
                      name: token.name,
                      scopeSummary: lower(scopeSummary(token.scopes)),
                      name2: sa.name,
                    })
              }
              usage={
                <>
                  {t('Use it as')}{' '}
                  <code className="font-mono">
                    Authorization: Bearer {token.token.slice(0, 5)}…
                  </code>
                </>
              }
              onDone={() => onClose(sa.id)}
            />
          ) : sa ? (
            <TokenForm
              service
              step={2}
              stepCount={3}
              title={t('Create a token for {name}', { name: sa.name })}
              description={t('Optional. You can also create tokens later in the service account.')}
              orgs={[
                {
                  id: org.id,
                  name: org.name,
                  perms: saPerms(sa, roles.data),
                  maxDays: policy.data?.token_max_days,
                  allowNever: policy.data?.allow_non_expiring_tokens,
                },
              ]}
              onCancel={() => onClose(sa.id)}
              create={async (_, item) => {
                setToken(await createServiceToken(org.id, sa.id, item))
                await qc.invalidateQueries({ queryKey: keys.org(org.id) })
              }}
            />
          ) : (
            <form onSubmit={submit} noValidate className="flex flex-col gap-5">
              <DialogHeader step={1} stepCount={3}>
                <DialogTitle>{t('Create a service account')}</DialogTitle>
                <DialogDescription>
                  {t(
                    'A non-human member of {name} for CI, integrations or AI agents. Its tokens never get more than its role.',
                    { name: org.name },
                  )}
                </DialogDescription>
              </DialogHeader>
              {error && <Banner tone="danger">{error}</Banner>}
              <Field
                label={t('Name')}
                error={
                  tried && !name.trim()
                    ? t('Name it after its job, e.g. “GitHub deploys”.')
                    : undefined
                }
              >
                <Input
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  maxLength={100}
                  autoFocus
                />
              </Field>
              <Field label={t('Description')} helper={t('Optional. Who owns it, where it runs.')}>
                <Input
                  value={description}
                  onChange={(e) => setDescription(e.target.value)}
                  maxLength={500}
                />
              </Field>
              <Field label={t('Kind')}>
                <Select
                  value={kind}
                  onValueChange={(v) => setKind(v as SaKind)}
                  // Agents are connected under AI access (supervisor, group, networks).
                  options={SA_KINDS.filter((k) => k.value !== 'agent')}
                />
              </Field>
              <RoleSelect
                roles={roles.data}
                options={SA_ROLES}
                value={role}
                onChange={setRole}
                actorPerms={org.permissions}
              />
              {VISITOR_DATA_ROLES.includes(role) && (
                <CheckRow
                  id={`${id}-vd`}
                  label={t('Visitor-level data')}
                  description={t('Its tokens may read the visits log and visitor profiles.')}
                  checked={visitorData}
                  onChange={setVisitorData}
                />
              )}
              <DialogFooter>
                <Button onClick={() => onClose()}>{t('Cancel')}</Button>
                <Button type="submit" variant="primary" loading={busy}>
                  {t('Create service account')}
                </Button>
              </DialogFooter>
            </form>
          )}
        </ReauthGate>
      </DialogContent>
    </Dialog>
  )
}

/**
 * The inspector sheet (docks from 96rem): details, tokens (create and revoke as in-sheet steps),
 * Disable/Enable with Undo, and Delete confirmed in the footer (never a stacked modal).
 */
function ServiceAccountSheet({
  org,
  sa,
  onClose,
  onDeleted,
  onCloseAutoFocus,
}: {
  org: MeOrg
  sa: ServiceAccount
  onClose: () => void
  onDeleted: () => void
  onCloseAutoFocus: (e: Event) => void
}) {
  const qc = useQueryClient()
  const roles = useRoles()
  const tokens = useServiceAccountTokens(org.id, sa.id)
  const policy = usePolicy(org.id)
  const [mode, setMode] = useState<'view' | 'token' | CreatedToken>('view')
  const [revoking, setRevoking] = useState<Token>()
  const [confirming, setConfirming] = useState(false)
  const [busy, setBusy] = useState<'status' | 'delete' | 'revoke'>()
  const [error, setError] = useState<string>()
  const deleteButton = useRef<HTMLButtonElement>(null)
  const createButton = useRef<HTMLButtonElement>(null)
  const promptId = useId()
  const secret = typeof mode === 'object'
  const refresh = () => qc.invalidateQueries({ queryKey: keys.org(org.id, 'service-accounts') })

  async function setDisabled(disabled: boolean, undo = false) {
    setBusy('status')
    setError(undefined)
    try {
      await updateServiceAccount(org.id, sa.id, { disabled })
      await refresh()
      toast({
        title: disabled
          ? t('{name} disabled', { name: sa.name })
          : t('{name} enabled', { name: sa.name }),
        description: disabled ? t('Its tokens stop working until you enable it.') : undefined,
        tone: 'success',
        action: undo
          ? undefined
          : { label: t('Undo'), onClick: () => void setDisabled(!disabled, true) },
      })
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(undefined)
    }
  }

  /** Back from the revoke step: focus a token's Revoke button, else Create token (§5.2). */
  function focusToken(id?: number) {
    if (id !== undefined) return focusRow(id)
    const el = sa.disabled ? deleteButton.current : createButton.current
    el?.focus()
  }

  function cancelRevoke() {
    const id = revoking?.id
    setRevoking(undefined)
    setError(undefined)
    focusToken(id)
  }

  async function revokeToken(item: Token) {
    const list = tokens.data ?? []
    const i = list.findIndex((x) => x.id === item.id)
    const next = list[i + 1] ?? list[i - 1]
    setBusy('revoke')
    setError(undefined)
    try {
      await revokeServiceToken(org.id, sa.id, item.id)
      await qc.invalidateQueries({ queryKey: keys.org(org.id) })
      setRevoking(undefined)
      toast({ title: t('“{name}” revoked', { name: item.name }), tone: 'success' })
      focusToken(next?.id)
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(undefined)
    }
  }

  async function remove() {
    setBusy('delete')
    setError(undefined)
    try {
      await deleteServiceAccount(org.id, sa.id)
      toast({ title: t('{name} deleted', { name: sa.name }), tone: 'success' })
      onDeleted()
      await refresh()
    } catch (e) {
      setError(errorText(e))
      setBusy(undefined)
    }
  }

  return (
    // While the secret shows, only its Done closes (ShowOnce handles Esc); in the revoke step Esc
    // and ✕ go back to the details.
    <Sheet
      open
      onOpenChange={(o) => {
        if (o || secret || busy === 'revoke') return
        if (revoking) cancelRevoke()
        else onClose()
      }}
    >
      <SheetContent aria-describedby={undefined} onCloseAutoFocus={onCloseAutoFocus}>
        <ReauthGate>
          {secret ? (
            <ShowOnceSecret token={mode} onDone={() => setMode('view')} />
          ) : revoking ? (
            <>
              <DialogHeader id={`${promptId}-revoke`}>
                <DialogTitle>{t('Revoke “{name}”?', { name: revoking.name })}</DialogTitle>
                <p className="text-callout text-fg-muted">
                  {t(
                    'Scripts and apps using this token stop working immediately. This can’t be undone.',
                  )}
                </p>
              </DialogHeader>
              <p className="text-callout text-fg-muted">
                <span className="font-mono">{revoking.display}</span> ·{' '}
                {scopeSummary(revoking.scopes)}
              </p>
              {error && <Banner tone="danger">{error}</Banner>}
              <DialogFooter>
                <Button autoFocus aria-describedby={`${promptId}-revoke`} onClick={cancelRevoke}>
                  {t('Cancel')}
                </Button>
                <Button
                  variant="danger"
                  loading={busy === 'revoke'}
                  onClick={() => void revokeToken(revoking)}
                >
                  {t('Revoke token')}
                </Button>
              </DialogFooter>
            </>
          ) : mode === 'token' ? (
            <TokenForm
              service
              title={t('New token for {name}', { name: sa.name })}
              description={t('A service token (adks_) acts as this service account.')}
              orgs={[
                {
                  id: org.id,
                  name: org.name,
                  perms: saPerms(sa, roles.data),
                  // Agents' tokens live at most 90 days (MCP concept §5), or never if an owner or
                  // admin says so, whatever the org policy (§12.8); other tokens follow the policy.
                  maxDays:
                    sa.kind === 'agent'
                      ? Math.min(90, policy.data?.token_max_days ?? 90)
                      : policy.data?.token_max_days,
                  allowNever:
                    sa.kind === 'agent'
                      ? ['owner', 'admin'].includes(org.role)
                      : policy.data?.allow_non_expiring_tokens,
                },
              ]}
              onCancel={() => setMode('view')}
              create={async (_, item) => {
                setMode(await createServiceToken(org.id, sa.id, item))
                await qc.invalidateQueries({ queryKey: keys.org(org.id) })
              }}
            />
          ) : (
            <>
              <DialogHeader>
                <DialogTitle>{sa.name}</DialogTitle>
                <DialogDescription>
                  {[
                    kindLabel(sa.kind),
                    sa.visitor_data
                      ? t('{role} with visitor data', { role: roleLabel(sa.role) })
                      : roleLabel(sa.role),
                    t('created {date}', { date: formatDate(sa.created_at) }),
                  ].join(' · ')}
                </DialogDescription>
              </DialogHeader>
              {sa.description && <p className="text-body text-fg">{sa.description}</p>}
              {sa.disabled && (
                <Banner tone="warning">{t('Disabled: its tokens don’t work.')}</Banner>
              )}
              {error && <Banner tone="danger">{error}</Banner>}
              <section aria-labelledby={`${promptId}-tokens`} className="flex flex-col gap-2">
                <div className="flex items-center justify-between gap-3">
                  <h3 id={`${promptId}-tokens`} className="text-headline text-fg">
                    {t('Tokens')}
                  </h3>
                  <Button
                    ref={createButton}
                    size="sm"
                    disabled={sa.disabled}
                    onClick={() => setMode('token')}
                  >
                    {t('Create token')}
                  </Button>
                </div>
                <Card clip>
                  {tokens.isPending ? (
                    <Skeleton className="m-4 h-4 w-40" />
                  ) : (
                    <TokenList
                      tokens={tokens.data ?? []}
                      empty={t('No tokens yet.')}
                      onRevoke={(item) => {
                        setError(undefined)
                        setRevoking(item)
                      }}
                    />
                  )}
                </Card>
              </section>
              <DialogFooter>
                {confirming ? (
                  <>
                    <p id={promptId} className="mr-auto text-callout text-fg">
                      {t(
                        'Delete {name}? Its tokens stop working immediately. This can’t be undone.',
                        { name: sa.name },
                      )}
                    </p>
                    <Button
                      autoFocus
                      aria-describedby={promptId}
                      onClick={() => {
                        setConfirming(false)
                        requestAnimationFrame(() => deleteButton.current?.focus())
                      }}
                    >
                      {t('Cancel')}
                    </Button>
                    <Button
                      variant="danger"
                      loading={busy === 'delete'}
                      onClick={() => void remove()}
                    >
                      {t('Delete service account')}
                    </Button>
                  </>
                ) : (
                  <>
                    <DangerButton
                      ref={deleteButton}
                      className="mr-auto"
                      onClick={() => setConfirming(true)}
                    >
                      {t('Delete…')}
                    </DangerButton>
                    <Button
                      loading={busy === 'status'}
                      onClick={() => void setDisabled(!sa.disabled)}
                    >
                      {sa.disabled ? t('Enable') : t('Disable')}
                    </Button>
                  </>
                )}
              </DialogFooter>
            </>
          )}
        </ReauthGate>
      </SheetContent>
    </Sheet>
  )
}
