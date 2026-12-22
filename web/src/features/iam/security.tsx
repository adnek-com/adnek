import { useQueryClient } from '@tanstack/react-query'
import { ChevronDown, ChevronUp } from 'lucide-react'
import { type FormEvent, useEffect, useId, useRef, useState } from 'react'
import {
  FormPage,
  Group,
  LongFormPage,
  NoAccess,
  Row,
  Section,
  SkeletonRows,
  TwoStep,
} from '@/components/settings/page'
import { usePaneAction } from '@/components/settings/pane-action'
import { useRowFocus } from '@/components/settings/row-focus'
import { Badge } from '@/components/ui/badge'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/input'
import { RelTime } from '@/components/ui/rel-time'
import { toast } from '@/components/ui/toast'
import { keys } from '@/lib/api/keys'
import { formatDate } from '@/lib/format'
import { t, tr } from '@/lib/i18n'
import {
  changePassword,
  createPasskeyCredential,
  deletePasskey,
  disableTotp,
  errorText,
  type MeUser,
  type Passkey,
  renamePasskey,
  revokeOtherSessions,
  revokeSession,
  type SessionInfo,
  savePasskey,
  usePasskeys,
  useSessions,
  useSetupStatus,
} from './api'
import { ReauthGate } from './reauth-dialog'
import { MIN_PASSWORD, passwordError } from './setup-wizard'
import { RegenerateCodesDialog, TotpDialog } from './totp-dialog'
import { isPasskeyCancel, passkeysSupported } from './webauthn'
import { methodLabel, SIGN_IN, textCol, twoStepOn, useSessionUser, useSort } from './you-common'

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
        <Card clip>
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
          await qc.invalidateQueries({ queryKey: keys.me() })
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
          await qc.invalidateQueries({ queryKey: keys.me('sessions') })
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
  const list = passkeys.data ?? []
  const kind = (k: Passkey) => (k.synced ? t('Synced') : t('This device'))
  const columns: DataTableColumn<Passkey>[] = [
    {
      id: 'name',
      header: t('Name'),
      kind: 'dimension',
      value: (k) => k.name || t('Passkey'),
      render: (k) => (
        <span>
          {renaming === k.id ? (
            <PasskeyNameInput
              passkey={k}
              onDone={() => {
                setRenaming(undefined)
                requestAnimationFrame(() =>
                  rows.root.current
                    ?.querySelector<HTMLElement>(`[data-row-id="${k.id}"] button`)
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
        list.length > 0 && (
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
          : list.length === 1
            ? t('Add a second passkey (e.g. on your phone) as a backup.')
            : t(
                'A passkey signs you in with your fingerprint, face or device PIN. It counts as two steps.',
              )
      }
    >
      <Card ref={rows.root} clip>
        {/* Empty: one 44 px row, not an empty table (v3 §3). */}
        {passkeys.isSuccess && list.length === 0 ? (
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
            rows={list}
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
      </Card>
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
          await qc.invalidateQueries({ queryKey: keys.me() })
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
      await qc.invalidateQueries({ queryKey: keys.me('passkeys') })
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
        <span className="flex max-w-full flex-col items-start">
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
      <Card ref={rows.root} id={tableId} clip>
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
      </Card>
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
          await qc.invalidateQueries({ queryKey: keys.me('sessions') })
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
      await qc.invalidateQueries({ queryKey: keys.me() })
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
