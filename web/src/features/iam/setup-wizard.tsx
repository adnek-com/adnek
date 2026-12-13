import { useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { CheckCircle2 } from 'lucide-react'
import { type FormEvent, useEffect, useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code-block'
import { Combobox } from '@/components/ui/combobox'
import { Field, Input } from '@/components/ui/input'
import { Stepper } from '@/components/ui/stepper'
import { ProfilePicker } from '@/features/sites/site-profile'
import {
  browserTimeZone,
  currencyOptions,
  defaultCurrency,
  normalizeDomain,
  type SiteForm,
  siteErrors,
  timeZoneOptions,
} from '@/features/sites/sites-api'
import { useSnippet } from '@/features/tracking/tracking-api'
import { ApiError, api, useSiteDetail } from '@/lib/api/client'
import { t, tr } from '@/lib/i18n'
import { setLastSite } from '@/lib/last-site'
import { PROFILES } from '@/lib/modules'
import { completeSetup, errorText, login, useSetupStatus } from './api'
import { AuthLayout, Code } from './auth-layout'

type Step = 'token' | 'account' | 'org' | 'site' | 'install' | 'done'

interface Saved {
  step: Step
  name: string
  email: string
  orgName: string
  site: SiteForm
  siteId?: number
  orgCount?: number
}

const KEY = 'adnek_setup'
function load(): Partial<Saved> {
  try {
    return JSON.parse(sessionStorage.getItem(KEY) ?? '{}') as Partial<Saved>
  } catch {
    return {}
  }
}
function save(s: Saved) {
  try {
    // Never the password or the token: a reload asks for the password again.
    sessionStorage.setItem(KEY, JSON.stringify(s))
  } catch {
    // Storage blocked: the wizard is not resumable, nothing else changes.
  }
}

export const MIN_PASSWORD = 15

export function passwordError(pw: string, confirm: string): string | undefined {
  if ([...pw].length < MIN_PASSWORD)
    return t('Use at least {MIN_PASSWORD} characters. A short sentence works well.', {
      MIN_PASSWORD,
    })
  if ([...pw].length > 256) return t('Use at most 256 characters.')
  if (pw !== confirm) return t('The passwords don’t match.')
  return undefined
}

/**
 * First-run setup: setup token from the server log → first
 * administrator → organization → first site → snippet with live "waiting for the first event".
 * Token-only upgrades (organizations exist) skip organization and site. Resumable per tab.
 */
export function SetupWizard({ token: urlToken }: { token?: string }) {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const status = useSetupStatus()
  const upgrade = !!status.data?.orgs_exist
  const [s, setS] = useState<Saved>(() => {
    const l = load()
    return {
      step: l.step ?? (urlToken ? 'account' : 'token'),
      name: l.name ?? '',
      email: l.email ?? '',
      orgName: l.orgName ?? '',
      site: l.site ?? {
        name: '',
        domain: '',
        timezone: browserTimeZone(),
        currency: defaultCurrency(),
      },
      siteId: l.siteId,
      orgCount: l.orgCount,
    }
  })
  const [token, setToken] = useState(urlToken ?? '')
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const update = (patch: Partial<Saved>) =>
    setS((x) => {
      const n = { ...x, ...patch }
      save(n)
      return n
    })
  const go = (step: Step) => {
    setError(undefined)
    update({ step })
  }
  const finished = s.step === 'install' || s.step === 'done'

  // Setup already done and this tab did not do it: the app (UX-18: a signed-in person lands on their
  // sites; the app's session guard sends everyone else to sign in).
  useEffect(() => {
    if (status.data && !status.data.setup_required && !finished) {
      navigate({ to: '/', replace: true })
    }
  }, [status.data, finished, navigate])

  const steps: { id: Step; label: string }[] = upgrade
    ? [
        { id: 'token', label: t('Setup token') },
        { id: 'account', label: t('Your account') },
        { id: 'done', label: t('Done') },
      ]
    : [
        { id: 'token', label: t('Setup token') },
        { id: 'account', label: t('Your account') },
        { id: 'org', label: t('Organization') },
        { id: 'site', label: t('First site') },
        { id: 'install', label: t('Install') },
      ]
  const index = Math.max(
    0,
    steps.findIndex((x) => x.id === s.step || (s.step === 'done' && x.id === 'install')),
  )

  async function finish(withSite: boolean) {
    setBusy(true)
    setError(undefined)
    try {
      const host = normalizeDomain(s.site.domain)
      const res = await completeSetup({
        token: token.trim(),
        email: s.email.trim(),
        name: s.name.trim() || undefined,
        password,
        ...(upgrade
          ? {}
          : {
              org_name: s.orgName.trim() || undefined,
              ...(withSite && host
                ? {
                    site_name: s.site.name.trim(),
                    domain: host,
                    timezone: s.site.timezone,
                    currency: s.site.currency,
                  }
                : {}),
            }),
      })
      // The new administrator has no second factor yet, so the password signs in directly.
      await login(s.email.trim(), password)
      qc.clear()
      setPassword('')
      setConfirm('')
      if (res.site_id) setLastSite(res.site_id)
      // The setup API creates the site as a website; another kind sets its features right after.
      // Best effort: Settings › Features can change it any time.
      const kind = PROFILES.find((p) => p.id === s.site.profile)
      if (res.site_id && kind && kind.id !== 'website') {
        await api
          .PATCH('/api/v1/sites/{id}', {
            params: { path: { id: res.site_id } },
            body: { profile: kind.id, modules: kind.modules },
          })
          .catch(() => undefined)
      }
      update({
        step: res.site_id ? 'install' : 'done',
        siteId: res.site_id || undefined,
        orgCount: res.org_ids.length,
      })
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) {
        setError(
          t('The setup token is wrong or was already used. Copy it again from the server log.'),
        )
        update({ step: 'token' })
      } else {
        setError(errorText(e))
      }
    } finally {
      setBusy(false)
    }
  }

  const title = finished ? t('adnek is ready') : t('Set up adnek')
  return (
    <AuthLayout
      title={title}
      wide
      focusKey={s.step}
      aside={
        <Stepper
          steps={steps.map((x) => x.label)}
          current={finished && s.step === 'done' ? steps.length : index}
        />
      }
      subtitle={
        finished
          ? undefined
          : upgrade
            ? t('This install already has organizations. You become their owner and administrator.')
            : t('A few steps to your first dashboard. Nothing is sent anywhere but this server.')
      }
    >
      {error && (
        <Banner tone="danger" className="mb-4">
          {error}
        </Banner>
      )}
      {s.step === 'token' && (
        <TokenStep token={token} setToken={setToken} onNext={() => go('account')} />
      )}
      {s.step === 'account' && (
        <AccountStep
          name={s.name}
          email={s.email}
          password={password}
          confirm={confirm}
          onChange={(p) => {
            if (p.password !== undefined) setPassword(p.password)
            if (p.confirm !== undefined) setConfirm(p.confirm)
            if (p.name !== undefined || p.email !== undefined)
              update({ name: p.name ?? s.name, email: p.email ?? s.email })
          }}
          busy={busy}
          last={upgrade}
          onBack={() => go('token')}
          onNext={() => (upgrade ? void finish(false) : go('org'))}
        />
      )}
      {s.step === 'org' && (
        <OrgStep
          value={s.orgName}
          onChange={(orgName) => update({ orgName })}
          onBack={() => go('account')}
          onNext={() => go('site')}
        />
      )}
      {s.step === 'site' && (
        <SiteStep
          form={s.site}
          onChange={(site) => update({ site })}
          busy={busy}
          needsPassword={!password}
          onBack={() => go(password ? 'org' : 'account')}
          onSkip={() => void finish(false)}
          onNext={() => void finish(true)}
        />
      )}
      {s.step === 'install' && s.siteId && <InstallStep siteId={s.siteId} domain={s.site.domain} />}
      {s.step === 'done' && <DoneStep orgCount={s.orgCount ?? 1} />}
    </AuthLayout>
  )
}

function Actions({ onBack, children }: { onBack?: () => void; children: React.ReactNode }) {
  return (
    <div className="mt-2 flex flex-wrap items-center justify-end gap-3">
      {onBack && (
        <Button className="mr-auto" onClick={onBack}>
          {t('Back')}
        </Button>
      )}
      {children}
    </div>
  )
}

function TokenStep({
  token,
  setToken,
  onNext,
}: {
  token: string
  setToken: (v: string) => void
  onNext: () => void
}) {
  const [tried, setTried] = useState(false)
  const error = tried && !token.trim() ? t('Paste the setup token.') : undefined
  return (
    <form
      noValidate
      onSubmit={(e) => {
        e.preventDefault()
        setTried(true)
        if (token.trim()) onNext()
      }}
      className="flex flex-col gap-4"
    >
      <h2 className="text-title2 text-fg">{t('Setup token')}</h2>
      <p className="text-body text-fg-muted">
        {tr(
          'The server printed a one-time setup link when it started. Open that link, or paste the token from it. On Docker: {code}. No log at hand? Run {code2} instead.',
          {
            code: <Code>docker logs adnek</Code>,
            code2: <Code>adnek bootstrap --admin-email you@example.com</Code>,
          },
        )}
      </p>
      <Field label={t('Setup token')} error={error}>
        <Input
          value={token}
          onChange={(e) => setToken(e.target.value)}
          autoComplete="off"
          spellCheck={false}
          className="font-mono"
          autoFocus
        />
      </Field>
      <Actions>
        <Button type="submit" variant="primary">
          {t('Continue')}
        </Button>
      </Actions>
    </form>
  )
}

function AccountStep(props: {
  name: string
  email: string
  password: string
  confirm: string
  onChange: (p: Partial<{ name: string; email: string; password: string; confirm: string }>) => void
  busy: boolean
  last: boolean
  onBack: () => void
  onNext: () => void
}) {
  const [tried, setTried] = useState(false)
  const emailError = !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(props.email.trim())
    ? t('Enter your email address. It is how you sign in.')
    : undefined
  const pwError = passwordError(props.password, props.confirm)
  function submit(e: FormEvent) {
    e.preventDefault()
    setTried(true)
    if (!emailError && !pwError) props.onNext()
  }
  return (
    <form noValidate onSubmit={submit} className="flex flex-col gap-4">
      <h2 className="text-title2 text-fg">{t('Your account')}</h2>
      <p className="text-body text-fg-muted">
        {t('You become the owner and the administrator of this server.')}
      </p>
      <Field label={t('Name')} helper={t('Shown to people you invite.')}>
        <Input
          value={props.name}
          onChange={(e) => props.onChange({ name: e.target.value })}
          autoComplete="name"
          maxLength={200}
          autoFocus
        />
      </Field>
      <Field label={t('Email')} error={tried ? emailError : undefined}>
        <Input
          type="email"
          value={props.email}
          onChange={(e) => props.onChange({ email: e.target.value })}
          autoComplete="username"
          autoCapitalize="off"
          spellCheck={false}
        />
      </Field>
      <Field
        label={t('Password')}
        helper={t(
          'At least {MIN_PASSWORD} characters. After setup you can add a passkey and an authenticator app under Settings › Security.',
          { MIN_PASSWORD },
        )}
        error={tried && [...props.password].length < MIN_PASSWORD ? pwError : undefined}
      >
        <Input
          type="password"
          value={props.password}
          onChange={(e) => props.onChange({ password: e.target.value })}
          autoComplete="new-password"
        />
      </Field>
      <Field
        label={t('Repeat password')}
        error={tried && [...props.password].length >= MIN_PASSWORD ? pwError : undefined}
      >
        <Input
          type="password"
          value={props.confirm}
          onChange={(e) => props.onChange({ confirm: e.target.value })}
          autoComplete="new-password"
        />
      </Field>
      <Actions onBack={props.onBack}>
        <Button type="submit" variant="primary" loading={props.busy}>
          {props.last ? t('Create account') : t('Continue')}
        </Button>
      </Actions>
    </form>
  )
}

function OrgStep({
  value,
  onChange,
  onBack,
  onNext,
}: {
  value: string
  onChange: (v: string) => void
  onBack: () => void
  onNext: () => void
}) {
  const [tried, setTried] = useState(false)
  const error = tried && !value.trim() ? t('Name the organization, e.g. your company.') : undefined
  return (
    <form
      noValidate
      onSubmit={(e) => {
        e.preventDefault()
        setTried(true)
        if (value.trim()) onNext()
      }}
      className="flex flex-col gap-4"
    >
      <h2 className="text-title2 text-fg">{t('Organization')}</h2>
      <p className="text-body text-fg-muted">
        {t('Sites, members and API tokens belong to an organization. You can add more later.')}
      </p>
      <Field label={t('Organization name')} error={error}>
        <Input
          value={value}
          onChange={(e) => onChange(e.target.value)}
          maxLength={200}
          autoComplete="organization"
          placeholder={t('e.g. Acme Inc.')}
          autoFocus
        />
      </Field>
      <Actions onBack={onBack}>
        <Button type="submit" variant="primary">
          {t('Continue')}
        </Button>
      </Actions>
    </form>
  )
}

function SiteStep({
  form,
  onChange,
  busy,
  needsPassword,
  onBack,
  onSkip,
  onNext,
}: {
  form: SiteForm
  onChange: (f: SiteForm) => void
  busy: boolean
  needsPassword: boolean
  onBack: () => void
  onSkip: () => void
  onNext: () => void
}) {
  const [tried, setTried] = useState(false)
  const errors = siteErrors(form)
  const shown = tried ? errors : {}
  const set = (p: Partial<SiteForm>) => onChange({ ...form, ...p })
  const host = normalizeDomain(form.domain)
  if (needsPassword) {
    // Reloaded mid-setup: the password is never stored, so ask for it again.
    return (
      <div className="flex flex-col gap-4">
        <p className="text-body text-fg">{t('Enter your password again to finish setup.')}</p>
        <Actions>
          <Button variant="primary" onClick={onBack}>
            {t('Back to your account')}
          </Button>
        </Actions>
      </div>
    )
  }
  return (
    <form
      noValidate
      onSubmit={(e) => {
        e.preventDefault()
        setTried(true)
        if (Object.keys(errors).length === 0) onNext()
      }}
      className="flex flex-col gap-4"
    >
      <h2 className="text-title2 text-fg">{t('First site')}</h2>
      <p className="text-body text-fg-muted">
        {t('The website you want to measure. adnek counts visits without cookies.')}
      </p>
      <Field
        label={t('Domain')}
        helper={
          host && host !== form.domain.trim()
            ? t('Saved as {host}', { host })
            : t('Where the site runs, e.g. shop.example.com. Pasting a URL works too.')
        }
        error={shown.domain}
      >
        <Input
          value={form.domain}
          onChange={(e) => set({ domain: e.target.value })}
          onBlur={() => !form.name.trim() && host && set({ name: host.replace(/^www\./, '') })}
          inputMode="url"
          autoComplete="off"
          autoCapitalize="off"
          spellCheck={false}
          placeholder={t('e.g. shop.example.com')}
          autoFocus
        />
      </Field>
      <Field
        label={t('Name')}
        helper={t('Shown in the site switcher and reports.')}
        error={shown.name}
      >
        <Input value={form.name} onChange={(e) => set({ name: e.target.value })} maxLength={100} />
      </Field>
      <Field
        label={t('Time zone')}
        helper={t('Days in reports start at midnight in this zone.')}
        error={shown.timezone}
      >
        <Combobox
          label={t('Time zone')}
          value={form.timezone}
          onValueChange={(timezone) => set({ timezone })}
          options={timeZoneOptions()}
          searchPlaceholder={t('Find a time zone…')}
          emptyText={t('No time zone matches')}
        />
      </Field>
      <Field
        label={t('Currency')}
        helper={t('For revenue values of goals and events.')}
        error={shown.currency}
      >
        <Combobox
          label={t('Currency')}
          value={form.currency}
          onValueChange={(currency) => set({ currency })}
          options={currencyOptions()}
          searchPlaceholder={t('Find a currency…')}
          emptyText={t('No currency matches')}
        />
      </Field>
      <ProfilePicker value={form.profile ?? 'website'} onChange={(profile) => set({ profile })} />
      <Actions onBack={onBack}>
        <Button variant="ghost" onClick={onSkip} disabled={busy}>
          {t('Skip, add a site later')}
        </Button>
        <Button type="submit" variant="primary" loading={busy}>
          {t('Finish setup')}
        </Button>
      </Actions>
    </form>
  )
}

function InstallStep({ siteId, domain }: { siteId: number; domain: string }) {
  const navigate = useNavigate()
  const site = useSiteDetail(siteId, true).data
  const snippet = useSnippet(siteId)
  const live = !!site?.last_event_at
  const open = () => {
    sessionStorage.removeItem(KEY)
    navigate({ to: '/sites/$siteId', params: { siteId: String(siteId) } })
  }
  return (
    <div className="flex flex-col gap-4">
      <h2 className="text-title2 text-fg">{t('Install the snippet')}</h2>
      <p className="text-body text-fg-muted">
        {tr('Add this line to the {code} of every page on {value}.', {
          code: <Code>{'<head>'}</Code>,
          value: normalizeDomain(domain) ?? domain,
        })}
      </p>
      <CodeBlock code={snippet ?? ''} label={t('Copy snippet')} />
      <p aria-live="polite" className="flex items-center gap-2 text-body text-fg">
        {live ? (
          <>
            <CheckCircle2 aria-hidden="true" className="size-4 text-success" />
            {t('First event received. Tracking works.')}
          </>
        ) : (
          <>
            <span
              aria-hidden="true"
              className="size-2 rounded-full bg-fg-subtle motion-safe:animate-pulse-soft"
            />
            {t('Waiting for the first event… Open your site in another tab.')}
          </>
        )}
      </p>
      <Banner tone="info">
        {t(
          'Protect your account: add a passkey or an authenticator app under Settings › Security.',
        )}
      </Banner>
      <Actions>
        <Button variant={live ? 'primary' : 'secondary'} onClick={open}>
          {live ? t('Open Overview') : t('Continue without data')}
        </Button>
      </Actions>
    </div>
  )
}

function DoneStep({ orgCount }: { orgCount: number }) {
  const navigate = useNavigate()
  return (
    <div className="flex flex-col gap-4">
      <p className="text-body text-fg">
        {orgCount === 1
          ? t('Your account is the owner of the organization. Existing API tokens keep working.')
          : t(
              'Your account is the owner of {count} organizations. Existing API tokens keep working.',
              { count: orgCount },
            )}
      </p>
      <Banner tone="info">
        {t(
          'Protect your account: add a passkey or an authenticator app under Settings › Security.',
        )}
      </Banner>
      <Actions>
        <Button
          variant="secondary"
          onClick={() => {
            sessionStorage.removeItem(KEY)
            navigate({ to: '/settings/$pane', params: { pane: 'security' } })
          }}
        >
          {t('Set up two-step verification')}
        </Button>
        <Button
          variant="primary"
          onClick={() => {
            sessionStorage.removeItem(KEY)
            navigate({ to: '/' })
          }}
        >
          {t('Open adnek')}
        </Button>
      </Actions>
    </div>
  )
}
