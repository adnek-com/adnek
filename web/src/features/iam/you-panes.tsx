import { useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { AlertTriangle, Check, ChevronDown, ChevronUp, Copy, Download } from 'lucide-react'
import type * as React from 'react'
import { type FormEvent, useEffect, useId, useRef, useState } from 'react'
import {
  Aside,
  CollectionPage,
  Fact,
  FactList,
  FormPage,
  Group,
  LongFormPage,
  NoAccess,
  Row,
  Section,
} from '@/components/settings/page'
import { GroupSaveActions, useDirtyGroup } from '@/components/settings/save-bar'
import { Badge } from '@/components/ui/badge'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code-block'
import { DataTable, type DataTableColumn, type SortState } from '@/components/ui/data-table'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Field, Input } from '@/components/ui/input'
import { Select } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { toast } from '@/components/ui/toast'
import { ApiError, useSites } from '@/lib/api/client'
import { copyText } from '@/lib/clipboard'
import { t, tr } from '@/lib/i18n'
import { localeSettings, setStoredUiLanguage, UI_LANGUAGES, type UiLanguage } from '@/lib/locale'
import { cn } from '@/lib/utils'
import {
  beginTotp,
  changePassword,
  confirmTotp,
  createMyToken,
  createPasskeyCredential,
  deletePasskey,
  disableTotp,
  errorText,
  type Me,
  type MeUser,
  type OAuthGrant,
  type Passkey,
  regenerateRecoveryCodes,
  renamePasskey,
  requestEmailVerification,
  revokeMyOAuthGrant,
  revokeMyToken,
  revokeOtherSessions,
  revokeSession,
  roleLabel,
  type SessionInfo,
  savePasskey,
  setCurrentOrg,
  type Token,
  updateProfile,
  useCurrentOrg,
  useMe,
  useMyOAuthGrants,
  useMyTokens,
  usePasskeys,
  usePolicy,
  useSessions,
  useSetupStatus,
} from './api'
import { CheckRow, ConfirmDialog, formatDate, initials, RelTime } from './common'
import { scopeText } from './consent'
import { encodeQr, qrPath } from './qr'
import { ReauthGate } from './reauth-dialog'
import { MIN_PASSWORD, passwordError } from './setup-wizard'
import { CreateTokenDialog, scopeSummary } from './tokens'
import { isPasskeyCancel, passkeysSupported } from './webauthn'

/* settings.md §7 "You": Profile (T2), Sign-in & security (T4), API tokens and Connected apps (T3).
   Every dialog whose action may need step-up wraps its body in <ReauthGate> (§5.4: reauth is a
   step inside the current dialog). */

// ── Shared ───────────────────────────────────────────────────────────────────────────────────

/** You panes need a browser sign-in: tokens cannot change accounts. */
function useSessionUser(): { me?: Me; ok: boolean; pending: boolean } {
  const me = useMe()
  return {
    me: me.data,
    ok: me.data?.credential_type === 'session' && !!me.data.user,
    pending: me.isPending,
  }
}

const SIGN_IN = t('a browser sign-in')
const DAY = 86_400_000

/** §8 loading: rows as skeleton bars at their final height. */
function SkeletonRows({ rows = 3 }: { rows?: number }) {
  return (
    <div aria-busy="true">
      {['a', 'b', 'c', 'd'].slice(0, rows).map((k) => (
        <div
          key={k}
          className="flex h-(--set-row) items-center border-t px-(--card-p) first:border-t-0"
        >
          <Skeleton className="h-4 w-full" />
        </div>
      ))}
    </div>
  )
}

const Card = ({ children }: { children: React.ReactNode }) => (
  <div className="overflow-clip rounded-lg border bg-card">{children}</div>
)

/** Starts a ⌘K action (`?action=…`) once the pane is ready, then drops it from the URL. */
function usePaneAction(ready: boolean, run: (action: string) => void) {
  const { action } = useSearch({ strict: false }) as { action?: string }
  const navigate = useNavigate()
  const runRef = useRef(run)
  runRef.current = run
  useEffect(() => {
    if (!ready || !action) return
    runRef.current(action)
    void navigate({
      to: '.',
      search: ((s: Record<string, unknown>) => ({ ...s, action: undefined })) as never,
      replace: true,
    })
  }, [ready, action, navigate])
}

/** Primary cells carry `data-row={id}`: the row element to focus (table row, or the list row's ⋯). */
function rowEl(root: HTMLElement | null, id: string): HTMLElement | null {
  const row = root?.querySelector(`[data-row="${id}"]`)?.closest<HTMLElement>('tr, li')
  if (!row) return null
  return row.matches('tr') ? row : row.querySelector<HTMLElement>('button')
}

/**
 * §5.2 focus around a row's alert: after delete the next row (else the previous one, else the
 * empty state's action); after cancel the row itself. After create: `el(id)`.
 */
function useRowFocus() {
  const root = useRef<HTMLDivElement>(null)
  const plan = useRef<{ row: string; next?: string; gone: boolean }>(undefined)
  return {
    root,
    el: (id: number | string) => rowEl(root.current, String(id)),
    /** The alert for this row opens. */
    mark(id: number | string) {
      const ids = [...(root.current?.querySelectorAll<HTMLElement>('[data-row]') ?? [])].map(
        (e) => e.dataset.row,
      )
      const i = ids.indexOf(String(id))
      plan.current = { row: String(id), next: ids[i + 1] ?? ids[i - 1], gone: false }
    },
    /** The row was deleted. */
    gone() {
      if (plan.current) plan.current.gone = true
    },
    restore(e: Event) {
      const p = plan.current
      plan.current = undefined
      if (!p) return
      const el = !p.gone
        ? rowEl(root.current, p.row)
        : p.next
          ? rowEl(root.current, p.next)
          : root.current?.querySelector<HTMLElement>('button')
      if (!el) return
      e.preventDefault()
      el.focus()
    },
  }
}

function useSort(id: string, desc = false) {
  const [sort, onSortChange] = useState<SortState>({ id, desc })
  return { sort, onSortChange }
}

/** Text columns after the primary one: left-aligned, plain ink (DataTable's metric cell, restyled). */
const textCol = (w: string) => cn(w, 'text-left font-normal text-fg')

const METHOD: Record<string, string> = {
  password: t('Password'),
  passkey: t('Passkey'),
  totp: t('Password + app code'),
  recovery_code: t('Recovery code'),
}
const methodLabel = (m: string) => METHOD[m] ?? m
const twoStepOn = (u: MeUser) => u.totp || u.passkeys

function TwoStep({ on }: { on: boolean }) {
  return (
    <Fact parts={[on ? { text: t('On'), tone: 'good' } : { text: t('Off'), tone: 'attention' }]} />
  )
}

// ── Profile (T2) ─────────────────────────────────────────────────────────────────────────────

export function ProfilePane() {
  const { me, ok, pending } = useSessionUser()
  if (pending)
    return (
      <FormPage title={t('Profile')}>
        <Card>
          <SkeletonRows />
        </Card>
      </FormPage>
    )
  if (!ok || !me?.user)
    return (
      <FormPage title={t('Profile')}>
        <NoAccess pane={t('Profile')} reason={SIGN_IN} signIn />
      </FormPage>
    )
  return <ProfileForm me={me} />
}

const languageName = (l: string) => new Intl.DisplayNames([l], { type: 'language' }).of(l) ?? l

function ProfileForm({ me }: { me: Me }) {
  const qc = useQueryClient()
  const setup = useSetupStatus()
  const current = useCurrentOrg()
  const id = useId()
  const user = me.user
  // One source with Preferences › Language: this browser's UI language.
  const storedLang = localeSettings().uiLanguage
  const [name, setName] = useState(user.name)
  const [lang, setLang] = useState(storedLang)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string>()
  const [sent, setSent] = useState(false)
  const nameDirty = name.trim() !== user.name
  const dirty = nameDirty || lang !== storedLang
  const nameError = nameDirty && !name.trim() ? t('Enter your name.') : undefined

  const group = useDirtyGroup(t('Profile'), {
    dirty,
    saving,
    invalid: !!nameError,
    onDiscard: () => {
      setName(user.name)
      setLang(storedLang)
      setError(undefined)
    },
    onSave: async () => {
      setSaving(true)
      setError(undefined)
      try {
        const next = await updateProfile({
          name: name.trim(),
          ...(lang !== storedLang ? { locale: lang } : {}),
        })
        if (lang !== storedLang) {
          // Strings are loaded per page: a new language needs a reload.
          setStoredUiLanguage(lang as UiLanguage)
          window.location.reload()
        }
        qc.setQueryData(['me'], next)
        toast({ title: t('Changes saved'), tone: 'success' })
      } catch (e) {
        setError(errorText(e))
      } finally {
        setSaving(false)
      }
    },
  })

  async function resend() {
    try {
      await requestEmailVerification()
      setSent(true)
      toast({ title: t('Link sent to {email}', { email: user.email }), tone: 'success' })
    } catch (e) {
      setError(errorText(e))
    }
  }

  return (
    <FormPage
      title={t('Profile')}
      banner={error && <Banner tone="danger">{error}</Banner>}
      aside={<ProfileAside user={user} />}
    >
      <Group
        title={t('Profile')}
        footer={t('Your name is shown to members of your organizations.')}
      >
        <Row label={t('Name')} htmlFor={`${id}-name`}>
          <Input
            id={`${id}-name`}
            className={cn('w-64 max-sm:w-44', nameDirty && 'border-fg')}
            value={name}
            onChange={(e) => setName(e.target.value)}
            maxLength={200}
            autoComplete="name"
            aria-invalid={!!nameError || undefined}
            aria-describedby={nameError ? `${id}-name-err` : undefined}
          />
        </Row>
        {nameError && (
          <p
            id={`${id}-name-err`}
            className="px-(--card-p) pb-2 text-right text-callout text-danger"
          >
            {nameError}
          </p>
        )}
        <Row
          label={t('Email')}
          description={
            user.email_verified
              ? t('You sign in with this address. To change it, ask an administrator.')
              : t('Confirm it to join other organizations.')
          }
        >
          <span className="flex min-w-0 flex-col items-end gap-1">
            <span className="max-w-full truncate text-body text-fg">{user.email}</span>
            {user.email_verified ? (
              <Badge variant="success">
                <Check aria-hidden="true" />
                {t('Verified')}
              </Badge>
            ) : (
              <span className="flex items-center gap-2 text-callout">
                <span className="text-warning-subtle-fg dark:text-warning">
                  <AlertTriangle aria-hidden="true" className="mr-1 inline size-3.5 align-[-2px]" />
                  {t('Not verified')}
                </span>
                {setup.data?.email && (
                  <Button size="sm" variant="ghost" disabled={sent} onClick={() => void resend()}>
                    {sent ? t('Link sent') : t('Resend link')}
                  </Button>
                )}
              </span>
            )}
          </span>
        </Row>
        <Row
          label={t('Language')}
          description={t('Also in Preferences. Emails use it too.')}
          htmlFor={`${id}-lang`}
        >
          <Select
            id={`${id}-lang`}
            className="w-56 shrink-0 max-sm:w-40"
            value={lang}
            onValueChange={setLang}
            options={UI_LANGUAGES.map((l) => ({ value: l, label: languageName(l) }))}
          />
        </Row>
        <GroupSaveActions group={group} />
      </Group>

      <Group title={t('Organizations')}>
        {me.orgs.length === 0 && <Row label={t('You’re not in an organization yet.')} />}
        {me.orgs.map((o) => (
          <Row
            key={o.id}
            label={o.name}
            description={`${roleLabel(o.role)}${
              o.visitor_data && ['analyst', 'viewer'].includes(o.role)
                ? ` · ${t('visitor data')}`
                : ''
            }`}
          >
            {me.orgs.length > 1 &&
              (o.id === current?.id ? (
                <Badge>{t('Current')}</Badge>
              ) : (
                <Button
                  size="sm"
                  aria-label={t('Switch to {name}', { name: o.name })}
                  onClick={() => {
                    setCurrentOrg(o.id)
                    void qc.invalidateQueries({ queryKey: ['org'] })
                    toast({ title: t('Switched to {name}', { name: o.name }), tone: 'success' })
                  }}
                >
                  {t('Switch')}
                </Button>
              ))}
          </Row>
        ))}
      </Group>
    </FormPage>
  )
}

function ProfileAside({ user }: { user: MeUser }) {
  return (
    <Aside title={t('Account')}>
      <div className="flex items-center gap-3">
        {/* The bar's avatar style, at 48. */}
        <span
          aria-hidden="true"
          className="flex size-12 shrink-0 items-center justify-center rounded-full bg-selected text-body font-semibold tracking-[.02em] text-fg ring-1 ring-border-strong ring-inset"
        >
          {initials(user.name, user.email)}
        </span>
        <span className="flex min-w-0 flex-col">
          <span className="truncate text-body font-medium text-fg">{user.name || user.email}</span>
          {user.name && <span className="truncate text-callout text-fg-muted">{user.email}</span>}
        </span>
      </div>
      <FactList
        facts={[
          { label: t('Signed in with'), value: methodLabel(user.auth_method) },
          { label: t('2-step verification'), value: <TwoStep on={twoStepOn(user)} /> },
          ...(user.created_at
            ? [{ label: t('Account created'), value: formatDate(user.created_at) }]
            : []),
        ]}
      />
      <p className="text-callout text-fg-muted">
        {tr('Passkeys, password and where you’re signed in: {link}.', {
          link: (
            <Link
              to="/settings/$pane"
              params={{ pane: 'security' }}
              className="text-fg underline decoration-border-input underline-offset-[3px] hover:decoration-fg"
            >
              {t('Sign-in & security')}
            </Link>
          ),
        })}
      </p>
    </Aside>
  )
}

// ── Sign-in & security (T4) ──────────────────────────────────────────────────────────────────

const SECURITY = t('Sign-in & security')
const SECURITY_SECTIONS = [
  { id: 'passkeys', title: t('Passkeys') },
  { id: 'password', title: t('Password') },
  { id: 'two-step', title: t('Two-step verification') },
  { id: 'recovery-codes', title: t('Recovery codes') },
  { id: 'sessions', title: t('Sessions') },
]

export function SecurityPane() {
  const { me, ok, pending } = useSessionUser()
  if (pending)
    return (
      <LongFormPage title={SECURITY} sections={SECURITY_SECTIONS}>
        <Card>
          <SkeletonRows rows={4} />
        </Card>
      </LongFormPage>
    )
  if (!ok || !me?.user)
    return (
      <FormPage title={SECURITY}>
        <NoAccess pane={SECURITY} reason={SIGN_IN} signIn />
      </FormPage>
    )
  return <Security user={me.user} />
}

type SecurityDialog = 'password' | 'passkey' | 'totp' | 'totp-off' | 'codes' | 'others'

function Security({ user }: { user: MeUser }) {
  const qc = useQueryClient()
  const setup = useSetupStatus()
  const [dialog, setDialog] = useState<SecurityDialog>()
  const close = () => setDialog(undefined)
  const passkeysOn = setup.data?.passkeys !== false && passkeysSupported()
  const totpOn = setup.data?.totp !== false
  const secondFactor = twoStepOn(user)

  usePaneAction(true, (a) => {
    if (a === 'add-passkey' && passkeysOn) setDialog('passkey')
    else if (a === 'totp' && totpOn && !user.totp) setDialog('totp')
    else if (a === 'sign-out-others') setDialog('others')
  })

  return (
    <>
      <LongFormPage
        title={SECURITY}
        sections={SECURITY_SECTIONS}
        banner={
          !secondFactor && (
            <Banner tone="warning">
              {t(
                'Your account is protected by a password only. Add a passkey or an authenticator app.',
              )}
            </Banner>
          )
        }
      >
        <PasskeysSection enabled={passkeysOn} onAdd={() => setDialog('passkey')} />

        <Group id="password" title={t('Password')}>
          <Row
            label={t('Password')}
            description={
              user.has_password
                ? t('Changing it signs you out everywhere else.')
                : t('You sign in with passkeys only.')
            }
          >
            <Button size="sm" onClick={() => setDialog('password')}>
              {user.has_password ? t('Change…') : t('Set a password…')}
            </Button>
          </Row>
        </Group>

        <Group
          id="two-step"
          title={t('Two-step verification')}
          footer={!totpOn && t('Authenticator apps are turned off on this server.')}
        >
          <Row
            label={t('Authenticator app')}
            description={
              user.totp
                ? t('Sign-in asks for a 6-digit code after your password.')
                : t('Codes from an app like 1Password, Google Authenticator or Authy.')
            }
          >
            {user.totp ? (
              <span className="flex shrink-0 items-center gap-3 text-callout">
                <TwoStep on />
                <Button size="sm" onClick={() => setDialog('totp-off')}>
                  {t('Turn off…')}
                </Button>
              </span>
            ) : (
              totpOn && (
                <Button size="sm" onClick={() => setDialog('totp')}>
                  {t('Set up…')}
                </Button>
              )
            )}
          </Row>
        </Group>

        <Group id="recovery-codes" title={t('Recovery codes')}>
          <Row
            label={codesLabel(user.recovery_codes_left)}
            description={
              secondFactor
                ? user.recovery_codes_left === 0
                  ? t('Create codes so you can still sign in if you lose your phone or passkey.')
                  : t('Each code signs you in once if you lose your phone or passkey.')
                : t('Available once you add a passkey or an authenticator app.')
            }
          >
            {secondFactor && (
              <Button size="sm" onClick={() => setDialog('codes')}>
                {user.recovery_codes_left === 0 ? t('Create…') : t('Regenerate…')}
              </Button>
            )}
          </Row>
        </Group>

        {/* A table section like Passkeys: form column, never under the nav (§5.13.2). */}
        <SessionsSection onSignOutOthers={() => setDialog('others')} />
      </LongFormPage>

      {dialog === 'password' && <PasswordDialog hasPassword={user.has_password} onClose={close} />}
      {dialog === 'passkey' && <AddPasskeyDialog onClose={close} />}
      {dialog === 'totp' && <TotpDialog email={user.email} onClose={close} />}
      {dialog === 'codes' && <RegenerateCodesDialog onClose={close} />}
      <ConfirmDialog
        open={dialog === 'totp-off'}
        onOpenChange={(o) => !o && close()}
        title={t('Turn off the authenticator app?')}
        description={t(
          'Sign-in no longer asks for its codes. Organizations that require 2-step verification block you until you add another factor.',
        )}
        confirm={t('Turn off')}
        onConfirm={async () => {
          await disableTotp()
          await qc.invalidateQueries({ queryKey: ['me'] })
        }}
      />
      <ConfirmDialog
        open={dialog === 'others'}
        onOpenChange={(o) => !o && close()}
        title={t('Sign out other sessions?')}
        description={t('All other browsers and devices are signed out. This one stays signed in.')}
        confirm={t('Sign out')}
        onConfirm={async () => {
          await revokeOtherSessions()
          await qc.invalidateQueries({ queryKey: ['me', 'sessions'] })
        }}
      />
    </>
  )
}

/** "3 codes left"; older servers don't send the count. */
const codesLabel = (n?: number) =>
  n === undefined ? t('Recovery codes') : n === 1 ? t('1 code left') : t('{n} codes left', { n })

function PasskeysSection({ enabled, onAdd }: { enabled: boolean; onAdd: () => void }) {
  const qc = useQueryClient()
  const passkeys = usePasskeys()
  const rows = useRowFocus()
  const sort = useSort('added', true)
  const [removing, setRemoving] = useState<Passkey>()
  const [renaming, setRenaming] = useState<number>()
  const keys = passkeys.data ?? []
  const kind = (k: Passkey) => (k.synced ? t('Synced') : t('This device'))
  const columns: DataTableColumn<Passkey>[] = [
    {
      id: 'name',
      header: t('Name'),
      kind: 'dimension',
      value: (k) => k.name || t('Passkey'),
      render: (k) => (
        <span data-row={k.id}>
          {renaming === k.id ? (
            <PasskeyNameInput
              passkey={k}
              onDone={() => {
                setRenaming(undefined)
                requestAnimationFrame(() =>
                  rows.root.current
                    ?.querySelector<HTMLElement>(`[data-row="${k.id}"] button`)
                    ?.focus(),
                )
              }}
            />
          ) : (
            <button
              type="button"
              aria-label={t('Rename {name}', { name: k.name || t('Passkey') })}
              className="-mx-1 rounded-sm px-1 text-left hover:bg-muted"
              onClick={() => setRenaming(k.id)}
            >
              {k.name || t('Passkey')}
            </button>
          )}
        </span>
      ),
    },
    { id: 'kind', header: t('Kind'), kind: 'metric', value: kind, className: textCol('w-28') },
    {
      id: 'added',
      header: t('Added'),
      kind: 'metric',
      value: (k) => k.created_at,
      render: (k) => formatDate(k.created_at),
      className: textCol('w-32'),
    },
    {
      id: 'used',
      header: t('Last used'),
      kind: 'metric',
      value: (k) => k.last_used_at ?? '',
      render: (k) => <RelTime iso={k.last_used_at} />,
      className: textCol('w-32'),
    },
  ]
  return (
    <Section
      id="passkeys"
      title={t('Passkeys')}
      actions={
        enabled &&
        keys.length > 0 && (
          <Button size="sm" onClick={onAdd}>
            {t('Add passkey')}
          </Button>
        )
      }
      footnote={
        !enabled
          ? t(
              'Passkeys need ADNEK_SECRET_KEY and ADNEK_BASE_URL on the server, and a browser that supports them.',
            )
          : keys.length === 1
            ? t('Add a second passkey (e.g. on your phone) as a backup.')
            : t(
                'A passkey signs you in with your fingerprint, face or device PIN. It counts as two steps.',
              )
      }
    >
      <div ref={rows.root} className="overflow-clip rounded-lg border bg-card">
        {/* Empty: one 44 px row, not an empty table (v3 §3). */}
        {passkeys.isSuccess && keys.length === 0 ? (
          <Row label={t('No passkeys yet')}>
            {enabled && (
              <Button size="sm" onClick={onAdd}>
                {t('Add passkey')}
              </Button>
            )}
          </Row>
        ) : (
          <DataTable
            caption={t('Passkeys')}
            columns={columns}
            rows={keys}
            rowId={(k) => String(k.id)}
            rowHeight="single"
            {...sort}
            loading={passkeys.isPending}
            loadingRows={2}
            error={passkeys.isError ? errorText(passkeys.error) : undefined}
            onRetry={() => void passkeys.refetch()}
            rowActions={[
              { label: t('Rename'), onSelect: (k) => setRenaming(k.id) },
              {
                label: t('Remove…'),
                destructive: true,
                onSelect: (k) => {
                  rows.mark(k.id)
                  setRemoving(k)
                },
              },
            ]}
            listRow={{
              secondary: (k) => (
                <>
                  {tr('{kind} · last used {time}', {
                    kind: kind(k),
                    time: <RelTime iso={k.last_used_at} never={t('never')} />,
                  })}
                </>
              ),
            }}
          />
        )}
      </div>
      <ConfirmDialog
        open={!!removing}
        onOpenChange={(o) => !o && setRemoving(undefined)}
        onCloseAutoFocus={rows.restore}
        title={t('Remove “{name}”?', { name: removing?.name || 'Passkey' })}
        description={t(
          'You can’t sign in with it anymore. Remove it from your device’s password manager too.',
        )}
        confirm={t('Remove passkey')}
        onConfirm={async () => {
          if (!removing) return
          await deletePasskey(removing.id)
          rows.gone()
          await qc.invalidateQueries({ queryKey: ['me'] })
        }}
      />
    </Section>
  )
}

/** settings.md §4 inline rename: Enter (or leaving the field) saves, Esc cancels. */
function PasskeyNameInput({ passkey, onDone }: { passkey: Passkey; onDone: () => void }) {
  const qc = useQueryClient()
  const [name, setName] = useState(passkey.name)
  const busy = useRef(false)

  async function save() {
    const next = name.trim()
    if (busy.current) return
    if (!next || next === passkey.name) return onDone()
    busy.current = true
    try {
      await renamePasskey(passkey.id, next)
      await qc.invalidateQueries({ queryKey: ['me', 'passkeys'] })
      toast({ title: t('Passkey renamed to “{next}”', { next }), tone: 'success' })
    } catch (e) {
      toast({ title: t('Couldn’t rename the passkey'), description: errorText(e), tone: 'error' })
    }
    onDone()
  }

  return (
    <Input
      aria-label={t('Passkey name')}
      className="h-8 w-56 max-sm:w-40"
      value={name}
      maxLength={100}
      autoFocus
      autoComplete="off"
      onFocus={(e) => e.currentTarget.select()}
      onChange={(e) => setName(e.target.value)}
      onBlur={() => void save()}
      onKeyDown={(e) => {
        if (e.key === 'Enter') {
          e.preventDefault()
          void save()
        } else if (e.key === 'Escape') {
          e.preventDefault()
          e.stopPropagation()
          busy.current = true
          onDone()
        }
      }}
    />
  )
}

/** Collapsed Sessions table: this session plus the most recently active others. */
export const SESSIONS_SHOWN = 4

/** This session + the `others` most recently active other sessions (by `last_seen_at`). */
export function recentSessions(list: SessionInfo[], others = SESSIONS_SHOWN): SessionInfo[] {
  const byActive = [...list].sort((a, b) => Date.parse(b.last_seen_at) - Date.parse(a.last_seen_at))
  return [
    ...byActive.filter((s) => s.current),
    ...byActive.filter((s) => !s.current).slice(0, others),
  ]
}

function SessionsSection({ onSignOutOthers }: { onSignOutOthers: () => void }) {
  const qc = useQueryClient()
  const sessions = useSessions()
  const rows = useRowFocus()
  const sort = useSort('active', true)
  const [target, setTarget] = useState<SessionInfo>()
  const [all, setAll] = useState(false)
  const [live, setLive] = useState('')
  const toggle = useRef<HTMLButtonElement>(null)
  const tableId = useId()
  const list = sessions.data ?? []
  const recent = recentSessions(list)
  const more = list.length > recent.length
  function showAll(next: boolean) {
    setAll(next)
    setLive(
      next
        ? t('Showing all {length} sessions', { length: list.length })
        : t('Showing {length} of {length2} sessions', {
            length: recent.length,
            length2: list.length,
          }),
    )
    // Collapsing pulls the button up; keep it (and its focus) in view.
    if (!next) requestAnimationFrame(() => toggle.current?.scrollIntoView({ block: 'nearest' }))
  }
  const method = (s: SessionInfo) =>
    `${methodLabel(s.auth_method)}${s.aal >= 2 ? ` · ${t('2-step')}` : ''}`
  const device = (s: SessionInfo) => s.device || t('Unknown browser')
  const columns: DataTableColumn<SessionInfo>[] = [
    {
      id: 'device',
      header: t('Device'),
      kind: 'dimension',
      value: device,
      title: device,
      render: (s) => (
        <span data-row={s.id} className="flex max-w-full flex-col items-start">
          <span className="max-w-full truncate">{device(s)}</span>
          {s.current && <Badge>{t('This session')}</Badge>}
        </span>
      ),
    },
    {
      id: 'method',
      header: t('Sign-in method'),
      kind: 'metric',
      value: method,
      className: textCol('w-36'),
    },
    {
      id: 'location',
      header: t('Location'),
      kind: 'metric',
      value: (s) => s.ip_prefix,
      render: (s) => <span className="font-mono text-callout">{s.ip_prefix || '–'}</span>,
      className: textCol('w-36'),
    },
    {
      id: 'active',
      header: t('Last active'),
      kind: 'metric',
      value: (s) => s.last_seen_at,
      render: (s) => <RelTime iso={s.last_seen_at} />,
      className: textCol('w-36 whitespace-nowrap'),
    },
  ]
  return (
    <Section
      id="sessions"
      title={t('Sessions')}
      actions={
        list.length > 1 && (
          <Button size="sm" onClick={onSignOutOthers}>
            {t('Sign out other sessions…')}
          </Button>
        )
      }
      footnote={t('Location is the network your sign-in came from, shortened for privacy.')}
    >
      <div ref={rows.root} id={tableId} className="overflow-clip rounded-lg border bg-card">
        <DataTable
          caption={t('Sessions')}
          columns={columns}
          rows={all ? list : recent}
          rowId={(s) => String(s.id)}
          rowHeight="double"
          {...sort}
          loading={sessions.isPending}
          loadingRows={2}
          error={sessions.isError ? errorText(sessions.error) : undefined}
          onRetry={() => void sessions.refetch()}
          rowActions={[
            {
              label: t('Sign out…'),
              destructive: true,
              hidden: (s) => s.current,
              onSelect: (s) => {
                rows.mark(s.id)
                setTarget(s)
              },
            },
          ]}
          listRow={{
            secondary: (s) => (
              <>
                {method(s)} · <RelTime iso={s.last_seen_at} />
              </>
            ),
          }}
        />
        {/* Card footer (v3 §2.5): reveals the rest in place; the button keeps focus. */}
        {more && (
          <button
            ref={toggle}
            type="button"
            aria-expanded={all}
            aria-controls={tableId}
            onClick={() => showAll(!all)}
            className="flex min-h-11 w-full items-center gap-1 border-t px-(--card-p) text-left text-body font-medium text-fg hover:bg-muted focus-visible:-outline-offset-2"
          >
            {all ? t('Show fewer') : t('Show all {length} sessions', { length: list.length })}
            {all ? (
              <ChevronUp aria-hidden="true" className="size-3.5" />
            ) : (
              <ChevronDown aria-hidden="true" className="size-3.5" />
            )}
          </button>
        )}
      </div>
      <p aria-live="polite" className="sr-only">
        {live}
      </p>
      <ConfirmDialog
        open={!!target}
        onOpenChange={(o) => !o && setTarget(undefined)}
        onCloseAutoFocus={rows.restore}
        title={t('Sign out {value}?', { value: target ? device(target) : 'this session' })}
        description={t('That browser or device has to sign in again.')}
        confirm={t('Sign out')}
        onConfirm={async () => {
          if (!target) return
          await revokeSession(target.id)
          rows.gone()
          await qc.invalidateQueries({ queryKey: ['me', 'sessions'] })
        }}
      />
    </Section>
  )
}

/** Live hint under the new password: what's missing, then how strong. */
export function passwordHint(pw: string): string {
  const n = [...pw].length
  if (n === 0)
    return t('At least {MIN_PASSWORD} characters. A short sentence works well.', { MIN_PASSWORD })
  if (n < MIN_PASSWORD)
    return t('{MIN_PASSWORD} more characters.', { MIN_PASSWORD: MIN_PASSWORD - n })
  return n >= 24 || /\S\s+\S/.test(pw)
    ? t('Strong: a long passphrase.')
    : t('Good. Longer is stronger.')
}

function PasswordDialog({ hasPassword, onClose }: { hasPassword: boolean; onClose: () => void }) {
  const [pw, setPw] = useState('')
  const [confirm, setConfirm] = useState('')
  const [tried, setTried] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const err = passwordError(pw, confirm)
  const short = [...pw].length < MIN_PASSWORD
  async function submit(e: FormEvent) {
    e.preventDefault()
    setTried(true)
    if (err) return
    setBusy(true)
    setError(undefined)
    try {
      await changePassword(pw)
      toast({
        title: hasPassword ? t('Password changed') : t('Password set'),
        description: t('Other sessions were signed out.'),
        tone: 'success',
      })
      onClose()
    } catch (x) {
      setError(errorText(x))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent size="md">
        <ReauthGate>
          <form onSubmit={submit} noValidate className="flex flex-col gap-4">
            <DialogHeader>
              <DialogTitle>{hasPassword ? t('Change password') : t('Set a password')}</DialogTitle>
              <DialogDescription>
                {t('Other browsers and devices will be signed out.')}
              </DialogDescription>
            </DialogHeader>
            {error && <Banner tone="danger">{error}</Banner>}
            <Field
              label={t('New password')}
              helper={passwordHint(pw)}
              error={tried && short ? err : undefined}
            >
              <Input
                type="password"
                value={pw}
                onChange={(e) => setPw(e.target.value)}
                autoComplete="new-password"
                autoFocus
              />
            </Field>
            <Field label={t('Repeat password')} error={tried && !short ? err : undefined}>
              <Input
                type="password"
                value={confirm}
                onChange={(e) => setConfirm(e.target.value)}
                autoComplete="new-password"
              />
            </Field>
            <DialogFooter>
              <Button onClick={onClose}>{t('Cancel')}</Button>
              <Button type="submit" variant="primary" loading={busy}>
                {hasPassword ? t('Change password') : t('Set password')}
              </Button>
            </DialogFooter>
          </form>
        </ReauthGate>
      </DialogContent>
    </Dialog>
  )
}

function defaultPasskeyName(): string {
  const ua = navigator.userAgent
  if (/iPhone|iPad/.test(ua)) return t('iPhone or iPad')
  if (/Android/.test(ua)) return t('Android phone')
  if (/Mac/.test(ua)) return t('Mac')
  if (/Windows/.test(ua)) return t('Windows PC')
  return t('This device')
}

/** The browser prompt first (after the reauth step if needed), then name it and Save (§5.4). */
function AddPasskeyDialog({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient()
  const [cred, setCred] = useState<Awaited<ReturnType<typeof createPasskeyCredential>>>()
  const [name, setName] = useState(defaultPasskeyName)
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const started = useRef(false)

  async function prompt() {
    setError(undefined)
    try {
      setCred(await createPasskeyCredential())
    } catch (x) {
      setError(isPasskeyCancel(x) ? t('The passkey prompt was closed.') : errorText(x))
    }
  }
  useEffect(() => {
    if (started.current) return
    started.current = true
    void prompt()
  })

  async function save(e: FormEvent) {
    e.preventDefault()
    if (!cred) return
    setBusy(true)
    setError(undefined)
    try {
      const k = await savePasskey(cred, name.trim() || t('Passkey'))
      await qc.invalidateQueries({ queryKey: ['me'] })
      toast({ title: t('Passkey “{name}” added', { name: k.name }), tone: 'success' })
      onClose()
    } catch (x) {
      setError(errorText(x))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent size="md">
        <ReauthGate>
          {cred ? (
            <form onSubmit={save} noValidate className="flex flex-col gap-4">
              <DialogHeader>
                <DialogTitle>{t('Name your passkey')}</DialogTitle>
                <DialogDescription>{t('So you recognize it later in the list.')}</DialogDescription>
              </DialogHeader>
              {error && <Banner tone="danger">{error}</Banner>}
              <Field label={t('Name')}>
                <Input
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  maxLength={100}
                  autoFocus
                />
              </Field>
              <DialogFooter>
                <Button onClick={onClose}>{t('Cancel')}</Button>
                <Button type="submit" variant="primary" loading={busy}>
                  {t('Save')}
                </Button>
              </DialogFooter>
            </form>
          ) : (
            <>
              <DialogHeader>
                <DialogTitle>{t('Add a passkey')}</DialogTitle>
                <DialogDescription>
                  {t(
                    'Your browser asks where to save it: this device, your phone or a security key.',
                  )}
                </DialogDescription>
              </DialogHeader>
              {error ? (
                <Banner tone="danger">{error}</Banner>
              ) : (
                <p role="status" className="text-callout text-fg-muted">
                  {t('Waiting for your browser…')}
                </p>
              )}
              <DialogFooter>
                <Button onClick={onClose}>{t('Cancel')}</Button>
                {error && (
                  <Button variant="primary" autoFocus onClick={() => void prompt()}>
                    {t('Try again')}
                  </Button>
                )}
              </DialogFooter>
            </>
          )}
        </ReauthGate>
      </DialogContent>
    </Dialog>
  )
}

/** QR of the otpauth URI as inline SVG (dark on white in both themes, as scanners expect). */
export function QrCode({ value, label }: { value: string; label: string }) {
  const m = encodeQr(value)
  if (!m) return null
  const { d, size } = qrPath(m)
  return (
    <svg
      role="img"
      aria-label={label}
      viewBox={`0 0 ${size} ${size}`}
      className="size-40 shrink-0 rounded-md border"
      shapeRendering="crispEdges"
    >
      <rect width={size} height={size} fill="#fff" />
      <path d={d} fill="#000" />
    </svg>
  )
}

/** §5.4 TOTP: dialog lg, 3 steps (scan → 6-digit code, verified on the 6th digit → recovery codes). */
function TotpDialog({ email, onClose }: { email: string; onClose: () => void }) {
  const qc = useQueryClient()
  const id = useId()
  const [step, setStep] = useState<1 | 2 | 3>(1)
  const [setup, setSetup] = useState<{ secret: string; otpauth_uri: string }>()
  const [codes, setCodes] = useState<string[]>([])
  const [code, setCode] = useState('')
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const started = useRef(false)

  function begin() {
    setError(undefined)
    beginTotp()
      .then(setSetup)
      .catch((e) => setError(errorText(e)))
  }
  useEffect(() => {
    if (started.current) return
    started.current = true
    begin()
  })

  async function verify(value: string) {
    if (!setup || busy) return
    if (value.length !== 6) {
      setError(t('Enter the 6-digit code your app shows now.'))
      return
    }
    setBusy(true)
    setError(undefined)
    try {
      const res = await confirmTotp(setup.secret, value)
      setCodes(res.recovery_codes)
      setStep(3)
      void qc.invalidateQueries({ queryKey: ['me'] })
    } catch (x) {
      setError(
        x instanceof ApiError && (x.status === 401 || x.status === 422)
          ? t('That code didn’t match. Check the time on your phone and try the next code.')
          : errorText(x),
      )
    } finally {
      setBusy(false)
    }
  }

  return (
    // Step 3: the codes are shown once; only Done (after "I saved these codes") closes.
    <Dialog open onOpenChange={(o) => !o && step !== 3 && onClose()}>
      <DialogContent size="lg" hideClose={step === 3}>
        {step === 3 ? (
          <RecoveryCodesStep codes={codes} step={3} stepCount={3} onDone={onClose} />
        ) : (
          <ReauthGate>
            {step === 1 ? (
              <>
                <DialogHeader step={1} stepCount={3}>
                  <DialogTitle>{t('Scan this code')}</DialogTitle>
                  <DialogDescription>
                    {t('Scan it with your authenticator app to add {email}.', { email })}
                  </DialogDescription>
                </DialogHeader>
                {error && (
                  <Banner tone="danger">
                    {error}{' '}
                    <button type="button" className="underline" onClick={begin}>
                      {t('Try again')}
                    </button>
                  </Banner>
                )}
                {setup ? (
                  <div className="flex flex-wrap items-start gap-6">
                    <QrCode
                      value={setup.otpauth_uri}
                      label={t('QR code for your authenticator app')}
                    />
                    <div className="flex min-w-0 flex-1 basis-56 flex-col gap-2">
                      <p className="text-callout text-fg-muted">
                        {t('Can’t scan? Enter this key in the app:')}
                      </p>
                      <CodeBlock
                        code={setup.secret.replace(/(.{4})/g, '$1 ').trim()}
                        label={t('Copy key')}
                      />
                    </div>
                  </div>
                ) : (
                  !error && <Skeleton className="size-40" />
                )}
                <DialogFooter>
                  <Button onClick={onClose}>{t('Cancel')}</Button>
                  <Button variant="primary" disabled={!setup} onClick={() => setStep(2)}>
                    {t('Next')}
                  </Button>
                </DialogFooter>
              </>
            ) : (
              <form
                noValidate
                className="flex flex-col gap-4"
                onSubmit={(e) => {
                  e.preventDefault()
                  void verify(code)
                }}
              >
                <DialogHeader step={2} stepCount={3}>
                  <DialogTitle>{t('Enter the 6-digit code')}</DialogTitle>
                  <DialogDescription>
                    {t('The code your app shows now for adnek.')}
                  </DialogDescription>
                </DialogHeader>
                <Field label={t('Code from the app')} error={error}>
                  <Input
                    id={`${id}-code`}
                    inputMode="numeric"
                    autoComplete="one-time-code"
                    maxLength={6}
                    className="w-40 font-mono tracking-[.3em]"
                    value={code}
                    disabled={busy}
                    onChange={(e) => {
                      const v = e.target.value.replace(/\D/g, '').slice(0, 6)
                      setCode(v)
                      if (v.length === 6) void verify(v)
                    }}
                    autoFocus
                  />
                </Field>
                <DialogFooter>
                  <Button
                    variant="ghost"
                    className="mr-auto"
                    onClick={() => {
                      setError(undefined)
                      setStep(1)
                    }}
                  >
                    {t('Back')}
                  </Button>
                  <Button onClick={onClose}>{t('Cancel')}</Button>
                  <Button type="submit" variant="primary" loading={busy}>
                    {t('Verify')}
                  </Button>
                </DialogFooter>
              </form>
            )}
          </ReauthGate>
        )}
      </DialogContent>
    </Dialog>
  )
}

/** Recovery codes, shown once: 2 × 5 mono grid, Copy, Download; "I saved these codes" enables Done. */
function RecoveryCodesStep({
  codes,
  step,
  stepCount,
  onDone,
}: {
  codes: string[]
  step: number
  stepCount: number
  onDone: () => void
}) {
  const id = useId()
  const [ack, setAck] = useState(false)
  const text = codes.join('\n')
  const download = () => {
    const url = URL.createObjectURL(
      new Blob([t('adnek recovery codes (each works once)\n\n{text}\n', { text })], {
        type: 'text/plain',
      }),
    )
    const a = document.createElement('a')
    a.href = url
    a.download = 'adnek-recovery-codes.txt'
    a.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  return (
    <>
      <DialogHeader step={step} stepCount={stepCount}>
        <DialogTitle>{t('Save your recovery codes')}</DialogTitle>
        <DialogDescription>
          {t(
            'Each code signs you in once if you lose your phone or passkey. They are shown only now.',
          )}
        </DialogDescription>
      </DialogHeader>
      <ul
        aria-label={t('Recovery codes')}
        className="grid grid-cols-2 gap-x-6 gap-y-1.5 rounded-md border border-border-input bg-subtle px-4 py-3 font-mono text-callout text-fg"
      >
        {codes.map((c) => (
          <li key={c}>{c}</li>
        ))}
      </ul>
      <div className="flex flex-wrap gap-2">
        <Button onClick={() => void copyText(text, t('Recovery codes'))}>
          <Copy aria-hidden="true" />
          {t('Copy')}
        </Button>
        <Button onClick={download}>
          <Download aria-hidden="true" />
          {t('Download')}
        </Button>
      </div>
      <CheckRow id={`${id}-ack`} label={t('I saved these codes')} checked={ack} onChange={setAck} />
      <DialogFooter>
        <Button variant="primary" disabled={!ack} onClick={onDone}>
          {t('Done')}
        </Button>
      </DialogFooter>
    </>
  )
}

/** Dialog md: confirm (reauth step if needed) → the new codes. */
function RegenerateCodesDialog({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient()
  const [codes, setCodes] = useState<string[]>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  async function run() {
    setBusy(true)
    setError(undefined)
    try {
      setCodes((await regenerateRecoveryCodes()).recovery_codes)
      void qc.invalidateQueries({ queryKey: ['me'] })
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog open onOpenChange={(o) => !o && !codes && onClose()}>
      <DialogContent size="md" fullScreen hideClose={!!codes}>
        {codes ? (
          <RecoveryCodesStep codes={codes} step={2} stepCount={2} onDone={onClose} />
        ) : (
          <ReauthGate>
            <DialogHeader step={1} stepCount={2}>
              <DialogTitle>{t('Regenerate recovery codes')}</DialogTitle>
              <DialogDescription>
                {t('You get 10 new codes. Your current codes stop working right away.')}
              </DialogDescription>
            </DialogHeader>
            {error && <Banner tone="danger">{error}</Banner>}
            <DialogFooter>
              <Button autoFocus onClick={onClose}>
                {t('Cancel')}
              </Button>
              <Button variant="primary" loading={busy} onClick={() => void run()}>
                {t('Regenerate codes')}
              </Button>
            </DialogFooter>
          </ReauthGate>
        )}
      </DialogContent>
    </Dialog>
  )
}

// ── Tables shared by API tokens and Connected apps ───────────────────────────────────────────

/** Mono scope chips, max 2 + "+n"; the full list as a tooltip. */
export function ScopeChips({ scopes }: { scopes: string[] }) {
  return (
    <span
      className="flex min-w-0 items-center gap-1 overflow-hidden"
      title={scopes.map((s) => scopeText(s).label).join(', ')}
    >
      {scopes.slice(0, 2).map((s) => (
        <code
          key={s}
          className="shrink-0 rounded-sm border px-1.5 font-mono text-caption text-fg-muted"
        >
          {s}
        </code>
      ))}
      {scopes.length > 2 && (
        <span className="shrink-0 text-caption text-fg-muted">+{scopes.length - 2}</span>
      )}
    </span>
  )
}

/** "⚠ 6 days" within 14 days, "Never", the "Expired" badge, else the date. */
export function Expiry({ iso }: { iso: string | null }) {
  if (!iso) return <span className="text-fg-muted">{t('Never')}</span>
  const days = Math.ceil((Date.parse(iso) - Date.now()) / DAY)
  const abs = formatDate(iso)
  if (days <= 0)
    return (
      <Badge variant="danger" title={abs}>
        {t('Expired')}
      </Badge>
    )
  if (days <= 14)
    return (
      <span title={abs} className="text-warning-subtle-fg dark:text-warning">
        <AlertTriangle aria-hidden="true" className="mr-1 inline size-3.5 align-[-2px]" />
        <span className="sr-only">{t('Expires in')} </span>
        {days === 1 ? t('1 day') : `${days} days`}
      </span>
    )
  return <time dateTime={iso}>{abs}</time>
}

export function useSiteText() {
  const sites = useSites()
  return (ids: number[] | null, all = t('All websites and apps')) => {
    if (!ids?.length) return all
    const names = ids.map((id) => sites.data?.find((s) => s.id === id)?.name ?? `Site ${id}`)
    return names.length === 1
      ? (names[0] ?? all)
      : t('{count} websites and apps', { count: names.length })
  }
}

// ── API tokens (T3) ──────────────────────────────────────────────────────────────────────────

const TOKENS_LEDE = t(
  'Personal tokens act as you, with the scopes you choose. Use service accounts for CI and agents.',
)

export function TokensPane() {
  const { me, ok, pending } = useSessionUser()
  if (pending)
    return (
      <CollectionPage title={t('API tokens')} lede={TOKENS_LEDE}>
        <SkeletonRows rows={2} />
      </CollectionPage>
    )
  if (!ok || !me)
    return (
      <FormPage title={t('API tokens')}>
        <NoAccess pane={t('Managing API tokens')} reason={SIGN_IN} signIn />
      </FormPage>
    )
  return <Tokens me={me} />
}

function Tokens({ me }: { me: Me }) {
  const qc = useQueryClient()
  const tokens = useMyTokens()
  const org = useCurrentOrg()
  const policy = usePolicy(org?.id)
  const siteText = useSiteText()
  const rows = useRowFocus()
  const sort = useSort('token')
  const [creating, setCreating] = useState(false)
  const [revoking, setRevoking] = useState<Token>()
  const canCreate = me.orgs.length > 0
  const multiOrg = me.orgs.length > 1
  const orgName = (id: number) => me.orgs.find((o) => o.id === id)?.name ?? `Organization ${id}`

  usePaneAction(canCreate, (a) => a === 'new' && setCreating(true))

  const create = canCreate && (
    <Button variant="primary" onClick={() => setCreating(true)}>
      {t('Create token')}
    </Button>
  )
  const columns: DataTableColumn<Token>[] = [
    {
      id: 'token',
      header: t('Token'),
      kind: 'dimension',
      value: (item) => item.name,
      title: (item) => item.name,
      render: (item) => (
        <>
          <span data-row={item.id} className="flex items-center gap-2 font-medium">
            <span className="truncate">{item.name}</span>
            {item.legacy && <Badge variant="warning">{t('Legacy')}</Badge>}
          </span>
          <span className="text-callout text-fg-muted">
            <span className="font-mono">{item.display}</span>
            {multiOrg && ` · ${orgName(item.org_id)}`}
          </span>
        </>
      ),
    },
    {
      id: 'scopes',
      header: t('Scopes'),
      kind: 'metric',
      sortable: false,
      value: (item) => item.scopes.join(' '),
      render: (item) => <ScopeChips scopes={item.scopes} />,
      className: textCol('w-56'),
    },
    {
      id: 'sites',
      header: t('Websites and apps'),
      kind: 'metric',
      value: (item) => siteText(item.site_ids),
      className: textCol('w-32 truncate'),
    },
    {
      id: 'used',
      header: t('Last used'),
      kind: 'metric',
      value: (item) => item.last_used_at ?? '',
      render: (item) => <RelTime iso={item.last_used_at} />,
      className: textCol('w-28'),
    },
    {
      id: 'expires',
      header: t('Expires'),
      kind: 'metric',
      value: (item) => item.expires_at ?? '9999',
      render: (item) => <Expiry iso={item.expires_at} />,
      className: textCol('w-28'),
    },
  ]

  return (
    <CollectionPage
      title={t('API tokens')}
      lede={TOKENS_LEDE}
      empty={
        tokens.isSuccess &&
        tokens.data.length === 0 && <EmptyState size="page" title={t('No tokens yet.')} />
      }
      action={create}
      footnote={t(
        'A token never has more access than your role. Removing you from an organization revokes your tokens there.',
      )}
    >
      <div ref={rows.root}>
        <DataTable
          caption={t('Personal API tokens')}
          columns={columns}
          rows={tokens.data ?? []}
          rowId={(item) => String(item.id)}
          rowHeight="double"
          {...sort}
          loading={tokens.isPending}
          loadingRows={2}
          error={tokens.isError ? errorText(tokens.error) : undefined}
          onRetry={() => void tokens.refetch()}
          rowActions={[
            {
              label: t('Revoke…'),
              destructive: true,
              onSelect: (item) => {
                rows.mark(item.id)
                setRevoking(item)
              },
            },
          ]}
          listRow={{
            secondary: (item) => `${item.display} · ${scopeSummary(item.scopes)}`,
            trailing: (item) => <Expiry iso={item.expires_at} />,
          }}
          empty={<EmptyState title={t('No tokens yet.')} />}
        />
      </div>
      <ConfirmDialog
        open={!!revoking}
        onOpenChange={(o) => !o && setRevoking(undefined)}
        onCloseAutoFocus={rows.restore}
        title={t('Revoke “{name}”?', { name: revoking?.name })}
        description={t(
          'Scripts and apps using this token stop working immediately. This can’t be undone.',
        )}
        confirm={t('Revoke token')}
        onConfirm={async () => {
          if (!revoking) return
          await revokeMyToken(revoking.id)
          rows.gone()
          await qc.invalidateQueries({ queryKey: ['me', 'tokens'] })
        }}
      />
      <CreateTokenDialog
        open={creating}
        onOpenChange={setCreating}
        title={t('Create a personal token')}
        orgs={me.orgs.map((o) => ({
          id: o.id,
          name: o.name,
          perms: o.permissions,
          // ponytail: the token limit of the current org only; the API enforces each org's own.
          maxDays: o.id === org?.id ? policy.data?.token_max_days : undefined,
        }))}
        create={async (orgId, item) => {
          const res = await createMyToken(orgId, item)
          await qc.invalidateQueries({ queryKey: ['me', 'tokens'] })
          return res
        }}
        focusAfter={(item) => rows.el(item.id)}
      />
    </CollectionPage>
  )
}

// ── Connected apps (T3, OAuth grants) ────────────────────────────────────────────────────────

const APPS_LEDE = t(
  'Apps you approved to use adnek on your behalf, for example AI assistants over MCP.',
)

export function AppsPane() {
  const { me, ok, pending } = useSessionUser()
  if (pending)
    return (
      <CollectionPage title={t('Connected apps')} lede={APPS_LEDE}>
        <SkeletonRows rows={2} />
      </CollectionPage>
    )
  if (!ok || !me)
    return (
      <FormPage title={t('Connected apps')}>
        <NoAccess pane={t('Managing connected apps')} reason={SIGN_IN} signIn />
      </FormPage>
    )
  return <Apps me={me} />
}

const access = (g: OAuthGrant) => (/\/mcp\/?$/.test(g.resource) ? 'MCP' : 'REST API')

function Apps({ me }: { me: Me }) {
  const qc = useQueryClient()
  const grants = useMyOAuthGrants()
  const siteText = useSiteText()
  const rows = useRowFocus()
  const sort = useSort('app')
  const [target, setTarget] = useState<OAuthGrant>()
  const multiOrg = me.orgs.length > 1
  const host = (g: OAuthGrant) =>
    g.registration === 'dcr' ? (
      <Badge variant="warning">{t('Unverified app')}</Badge>
    ) : (
      g.client_host
    )
  const columns: DataTableColumn<OAuthGrant>[] = [
    {
      id: 'app',
      header: t('App'),
      kind: 'dimension',
      value: (g) => g.client_name,
      title: (g) => g.client_name,
      render: (g) => (
        <>
          <span data-row={g.id} className="flex items-center gap-2 font-medium">
            {g.logo_uri && (
              <img
                src={g.logo_uri}
                alt=""
                referrerPolicy="no-referrer"
                className="size-5 shrink-0 rounded-sm"
              />
            )}
            <span className="truncate">{g.client_name}</span>
          </span>
          <span className="text-callout text-fg-muted">
            {host(g)}
            {multiOrg && ` · ${g.org_name}`}
          </span>
        </>
      ),
    },
    {
      id: 'access',
      header: t('Access'),
      kind: 'metric',
      value: access,
      className: textCol('w-24'),
    },
    {
      id: 'scopes',
      header: t('Scopes'),
      kind: 'metric',
      sortable: false,
      value: (g) => g.scopes.join(' '),
      render: (g) => <ScopeChips scopes={g.scopes} />,
      className: textCol('w-56'),
    },
    {
      id: 'sites',
      header: t('Websites and apps'),
      kind: 'metric',
      value: (g) => siteText(g.site_ids, t('All your websites and apps')),
      className: textCol('w-32 truncate'),
    },
    {
      id: 'used',
      header: t('Last used'),
      kind: 'metric',
      value: (g) => g.last_used_at ?? '',
      render: (g) => <RelTime iso={g.last_used_at} />,
      className: textCol('w-28'),
    },
    {
      id: 'expires',
      header: t('Expires'),
      kind: 'metric',
      value: (g) => g.expires_at,
      render: (g) => <Expiry iso={g.expires_at} />,
      className: textCol('w-28'),
    },
  ]
  return (
    <CollectionPage
      title={t('Connected apps')}
      lede={APPS_LEDE}
      footnote={t('Disconnecting takes effect on the app’s next request.')}
    >
      <div ref={rows.root}>
        <DataTable
          caption={t('Connected apps')}
          columns={columns}
          rows={grants.data ?? []}
          rowId={(g) => String(g.id)}
          rowHeight="double"
          {...sort}
          loading={grants.isPending}
          loadingRows={2}
          error={grants.isError ? errorText(grants.error) : undefined}
          onRetry={() => void grants.refetch()}
          rowActions={[
            {
              label: t('Disconnect…'),
              destructive: true,
              onSelect: (g) => {
                rows.mark(g.id)
                setTarget(g)
              },
            },
          ]}
          listRow={{
            secondary: (g) => `${access(g)} · ${scopeSummary(g.scopes)}`,
            trailing: (g) => <RelTime iso={g.last_used_at} />,
          }}
          empty={
            <EmptyState title={t('No connected apps.')}>
              {t('When an MCP client like Claude asks for access, it appears here.')}
            </EmptyState>
          }
        />
      </div>
      <ConfirmDialog
        open={!!target}
        onOpenChange={(o) => !o && setTarget(undefined)}
        onCloseAutoFocus={rows.restore}
        title={t('Disconnect {client_name}?', { client_name: target?.client_name })}
        description={t('It will need your approval again to use {org_name}.', {
          org_name: target?.org_name ?? t('your organization'),
        })}
        confirm={t('Disconnect')}
        onConfirm={async () => {
          if (!target) return
          await revokeMyOAuthGrant(target.id)
          rows.gone()
          await qc.invalidateQueries({ queryKey: ['me', 'oauth-grants'] })
        }}
      />
    </CollectionPage>
  )
}
