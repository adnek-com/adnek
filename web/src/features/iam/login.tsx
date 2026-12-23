import { useQueryClient } from '@tanstack/react-query'
import { useNavigate, useRouter } from '@tanstack/react-router'
import { Building2, KeyRound } from 'lucide-react'
import { type FormEvent, useEffect, useId, useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { Input, Label } from '@/components/ui/input'
import { ApiError, api, unwrap } from '@/lib/api/client'
import { setToken } from '@/lib/auth'
import { t, tr } from '@/lib/i18n'
import {
  errorText,
  forgotPassword,
  type LoginResult,
  login,
  loginSecondFactor,
  loginWithPasskey,
  retryText,
  useSetupStatus,
} from './api'
import { AuthLayout, Code, FormError } from './auth-layout'
import { ssoErrorText, startSSO } from './sso-start'
import { isPasskeyCancel, passkeysSupported } from './webauthn'

type Step = 'password' | 'second' | 'forgot' | 'token' | 'sso'

const STEP_TITLES: Record<Step, string> = {
  // The wordmark above already names adnek.
  password: t('Sign in'),
  second: t('Two-step verification'),
  forgot: t('Reset your password'),
  token: t('Sign in with an API token'),
  sso: t('Continue with single sign-on'),
}

/** Problem → message. Never says whether the email or the password was wrong. */
function signInError(e: unknown, what: 'password' | 'code' | 'recovery' | 'passkey'): string {
  if (isPasskeyCancel(e)) return t('The passkey prompt was closed or timed out. Try again.')
  if (e instanceof ApiError) {
    if (e.status === 429) return t('Too many attempts. {retryText}', { retryText: retryText(e) })
    if (e.status === 401) {
      if (what === 'password') return t('The email or password is incorrect.')
      if (what === 'code') return t('That code didn’t work. Enter the current code from your app.')
      if (what === 'recovery') return t('That recovery code didn’t work. Each code works once.')
      return t('That passkey isn’t registered here. Sign in with your password instead.')
    }
    if (e.status === 503) return e.message
  }
  return errorText(e, t('Sign-in failed. Try again.'))
}

/**
 * /login: email + password → second factor (authenticator code, recovery code
 * or passkey); or a passkey right away. The API-token path stays as a secondary fallback.
 */
export function LoginPage({ redirect, ssoError }: { redirect?: string; ssoError?: string }) {
  const navigate = useNavigate()
  const router = useRouter()
  const qc = useQueryClient()
  const setup = useSetupStatus()
  // Servers without user accounts (token-only builds) answer 404 here: offer the token path.
  const accounts = !setup.isError
  const [step, setStep] = useState<Step>(ssoError ? 'sso' : 'password')
  const [notice, setNotice] = useState<string>()
  const ssoNotice = step === 'sso' && ssoError ? ssoErrorText(ssoError) : undefined

  useEffect(() => {
    if (setup.data?.setup_required) navigate({ to: '/setup', replace: true })
  }, [setup.data?.setup_required, navigate])

  function signedIn() {
    qc.clear()
    // redirect is a validated same-origin path+search, so push it verbatim.
    if (redirect) router.history.push(redirect)
    else navigate({ to: '/' })
  }

  const [attempt, setAttempt] = useState<LoginResult>()
  const [email, setEmail] = useState('')
  const step2 = (s: Step, n?: string) => {
    setNotice(n)
    setStep(s)
  }
  const current: Step = accounts || step === 'token' ? step : 'token'

  return (
    <AuthLayout
      title={STEP_TITLES[current]}
      focusKey={current}
      subtitle={
        current === 'second'
          ? t('Your password was correct. Confirm with your second factor.')
          : current === 'token' && !accounts
            ? t('This server signs in with API tokens.')
            : undefined
      }
    >
      {notice && (
        <Banner tone="info" className="mb-4">
          {notice}
        </Banner>
      )}
      {ssoNotice && (
        <Banner tone="danger" className="mb-4">
          {ssoNotice}
        </Banner>
      )}
      {current === 'password' && (
        <PasswordStep
          email={email}
          setEmail={setEmail}
          passkeys={!!setup.data?.passkeys}
          onResult={(r) => {
            if (r.status === 'authenticated') return signedIn()
            setAttempt(r)
            step2('second')
          }}
          onForgot={() => step2('forgot')}
          onToken={() => step2('token')}
          onSSO={setup.data?.sso ? () => step2('sso') : undefined}
        />
      )}
      {current === 'sso' && (
        <SSOStep
          email={email}
          setEmail={setEmail}
          redirect={redirect}
          onBack={() => step2('password')}
        />
      )}
      {current === 'second' && attempt && (
        <SecondFactorStep
          attempt={attempt}
          onDone={signedIn}
          onRestart={(n) => step2('password', n)}
        />
      )}
      {current === 'forgot' && (
        <ForgotStep email={email} smtp={!!setup.data?.email} onBack={(n) => step2('password', n)} />
      )}
      {current === 'token' && (
        <TokenStep onDone={signedIn} onBack={accounts ? () => step2('password') : undefined} />
      )}
    </AuthLayout>
  )
}

function PasswordStep({
  email,
  setEmail,
  passkeys,
  onResult,
  onForgot,
  onToken,
  onSSO,
}: {
  email: string
  setEmail: (v: string) => void
  passkeys: boolean
  onResult: (r: LoginResult) => void
  onForgot: () => void
  onToken: () => void
  onSSO?: () => void
}) {
  const id = useId()
  const [password, setPassword] = useState('')
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState<'password' | 'passkey'>()
  const [working, setWorking] = useState(false)

  async function run(kind: 'password' | 'passkey', fn: () => Promise<LoginResult>) {
    setBusy(kind)
    setError(undefined)
    try {
      onResult(await fn())
    } catch (e) {
      setError(signInError(e, kind))
    } finally {
      setBusy(undefined)
      setWorking(false)
    }
  }

  function submit(e: FormEvent) {
    e.preventDefault()
    if (!email.trim() || !password) {
      setError(t('Enter your email and password.'))
      return
    }
    void run('password', () => login(email.trim(), password, () => setWorking(true)))
  }

  const describedBy = error ? `${id}-error` : undefined
  return (
    <div className="flex flex-col gap-5">
      {((passkeys && passkeysSupported()) || onSSO) && (
        <>
          <div className="flex flex-col gap-3">
            {passkeys && passkeysSupported() && (
              <Button
                variant="secondary"
                className="w-full"
                loading={busy === 'passkey'}
                onClick={() => void run('passkey', () => loginWithPasskey())}
              >
                <KeyRound aria-hidden="true" />
                {t('Sign in with a passkey')}
              </Button>
            )}
            {onSSO && (
              <Button variant="secondary" className="w-full" onClick={onSSO}>
                <Building2 aria-hidden="true" />
                {t('Continue with SSO')}
              </Button>
            )}
          </div>
          <p className="flex items-center gap-3 text-caption text-fg-subtle" aria-hidden="true">
            <span className="h-px flex-1 bg-border" />
            {t('or')}
            <span className="h-px flex-1 bg-border" />
          </p>
        </>
      )}
      <form onSubmit={submit} noValidate className="flex flex-col gap-4">
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-email`}>{t('Email')}</Label>
          <Input
            id={`${id}-email`}
            type="email"
            autoComplete="username"
            autoCapitalize="off"
            spellCheck={false}
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            aria-invalid={error ? true : undefined}
            aria-describedby={describedBy}
            autoFocus
          />
        </div>
        <div className="flex flex-col gap-1.5">
          <div className="flex items-baseline justify-between gap-4">
            <Label htmlFor={`${id}-password`}>{t('Password')}</Label>
            <Button variant="link" className="text-callout" onClick={onForgot}>
              {t('Forgot password?')}
            </Button>
          </div>
          <Input
            id={`${id}-password`}
            type="password"
            autoComplete="current-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            aria-invalid={error ? true : undefined}
            aria-describedby={describedBy}
          />
        </div>
        <FormError id={`${id}-error`}>{error}</FormError>
        <Button type="submit" variant="primary" className="w-full" loading={busy === 'password'}>
          {t('Sign in')}
        </Button>
        <PoWStatus working={working} />
      </form>
      <p className="border-t pt-4 text-callout text-fg-muted">
        {t('Automation or a server without accounts?')}
        <Button variant="link" className="text-callout" onClick={onToken}>
          {t('Sign in with an API token')}
        </Button>
      </p>
    </div>
  )
}

export function SecondFactorStep({
  attempt,
  onDone,
  onRestart,
}: {
  attempt: LoginResult
  onDone: () => void
  onRestart: (notice?: string) => void
}) {
  const id = useId()
  const methods = attempt.methods ?? []
  const hasTotp = methods.includes('totp')
  const hasPasskey = methods.includes('passkey') && passkeysSupported()
  const [method, setMethod] = useState<'totp' | 'recovery_code'>(hasTotp ? 'totp' : 'recovery_code')
  const [code, setCode] = useState('')
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState<'code' | 'passkey'>()
  const token = attempt.attempt_token ?? ''

  async function run(kind: 'code' | 'passkey', fn: () => Promise<unknown>) {
    setBusy(kind)
    setError(undefined)
    try {
      await fn()
      onDone()
    } catch (e) {
      // The attempt lives 5 minutes; after that only a fresh password step helps.
      if (e instanceof ApiError && e.status === 401 && e.type === 'unauthorized') {
        onRestart(t('The sign-in took longer than 5 minutes. Enter your password again.'))
        return
      }
      setError(
        signInError(e, kind === 'passkey' ? 'passkey' : method === 'totp' ? 'code' : 'recovery'),
      )
    } finally {
      setBusy(undefined)
    }
  }

  function submit(e: FormEvent) {
    e.preventDefault()
    if (!code.trim()) {
      setError(method === 'totp' ? t('Enter the 6-digit code.') : t('Enter a recovery code.'))
      return
    }
    void run('code', () => loginSecondFactor(token, method, code))
  }

  const totp = method === 'totp'
  return (
    <div className="flex flex-col gap-5">
      {hasPasskey && (
        <Button
          variant={hasTotp ? 'secondary' : 'primary'}
          className="w-full"
          loading={busy === 'passkey'}
          onClick={() => void run('passkey', () => loginWithPasskey(token))}
          autoFocus={!hasTotp}
        >
          <KeyRound aria-hidden="true" />
          {t('Use a passkey')}
        </Button>
      )}
      <form onSubmit={submit} noValidate className="flex flex-col gap-4">
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-code`}>
            {totp ? t('Authenticator code') : t('Recovery code')}
          </Label>
          <Input
            key={method}
            id={`${id}-code`}
            inputMode={totp ? 'numeric' : 'text'}
            autoComplete="one-time-code"
            autoCapitalize="off"
            spellCheck={false}
            maxLength={totp ? 7 : 32}
            value={code}
            onChange={(e) => setCode(e.target.value)}
            aria-invalid={error ? true : undefined}
            aria-describedby={`${id}-help${error ? ` ${id}-error` : ''}`}
            autoFocus={totp || !hasPasskey}
          />
          <p id={`${id}-help`} className="text-callout text-fg-muted">
            {totp
              ? t('The 6-digit code from your authenticator app.')
              : t(
                  'One of the codes you saved when you set up two-step verification. Each works once.',
                )}
          </p>
        </div>
        <FormError id={`${id}-error`}>{error}</FormError>
        <Button type="submit" variant="primary" className="w-full" loading={busy === 'code'}>
          {t('Verify')}
        </Button>
      </form>
      <div className="flex flex-col items-start gap-2 border-t pt-4 text-callout">
        {hasTotp && (
          <Button
            variant="link"
            className="text-callout"
            onClick={() => {
              setMethod(totp ? 'recovery_code' : 'totp')
              setCode('')
              setError(undefined)
            }}
          >
            {totp ? t('Use a recovery code instead') : t('Use your authenticator app instead')}
          </Button>
        )}
        <Button variant="link" className="text-callout" onClick={() => onRestart()}>
          {t('Start over')}
        </Button>
      </div>
    </div>
  )
}

function ForgotStep({
  email: initial,
  smtp,
  onBack,
}: {
  email: string
  smtp: boolean
  onBack: (notice?: string) => void
}) {
  const id = useId()
  const [email, setEmail] = useState(initial)
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const [working, setWorking] = useState(false)
  if (!smtp) {
    return (
      <div className="flex flex-col gap-4 text-body text-fg">
        <p>
          {t(
            'This server doesn’t send email. An administrator can create a reset link on the server:',
          )}
        </p>
        <Code>adnek user reset-password --email {initial || 'you@example.com'}</Code>
        <Button onClick={() => onBack()}>{t('Back to sign in')}</Button>
      </div>
    )
  }
  async function submit(e: FormEvent) {
    e.preventDefault()
    if (!email.includes('@')) {
      setError(t('Enter the email address of your account.'))
      return
    }
    setBusy(true)
    try {
      await forgotPassword(email.trim(), () => setWorking(true))
      onBack(
        t('If an account exists for {email}, we sent a reset link. It works for 30 minutes.', {
          email: email.trim(),
        }),
      )
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
      setWorking(false)
    }
  }
  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-4">
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${id}-email`}>{t('Email')}</Label>
        <Input
          id={`${id}-email`}
          type="email"
          autoComplete="username"
          value={email}
          onChange={(e) => setEmail(e.target.value)}
          aria-invalid={error ? true : undefined}
          aria-describedby={error ? `${id}-error` : undefined}
          autoFocus
        />
      </div>
      <FormError id={`${id}-error`}>{error}</FormError>
      <div className="flex flex-wrap justify-end gap-3">
        <Button onClick={() => onBack()}>{t('Back')}</Button>
        <Button type="submit" variant="primary" loading={busy}>
          {t('Send reset link')}
        </Button>
      </div>
      <PoWStatus working={working} />
    </form>
  )
}

/** Secondary fallback (dev/self-host): a bearer token, kept per tab (lib/auth). */
function TokenStep({ onDone, onBack }: { onDone: () => void; onBack?: () => void }) {
  const id = useId()
  const [token, setValue] = useState('')
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)

  async function submit(e: FormEvent) {
    e.preventDefault()
    const item = token.trim()
    // D27: the button stays enabled; validate on submit with an inline message.
    if (!/^adk[ps]?_/.test(item)) {
      setError(t('Paste a token that starts with adkp_, adks_ or adk_.'))
      return
    }
    setBusy(true)
    setError(undefined)
    try {
      // Validate against the API before storing it.
      await unwrap(api.GET('/api/v1/me', { headers: { Authorization: `Bearer ${item}` } }))
      setToken(item)
      onDone()
    } catch (err) {
      setError(
        err instanceof ApiError && err.status === 401
          ? t('This token was not accepted. Check that it is complete and not expired.')
          : t('Sign-in failed: {errorText}', { errorText: errorText(err) }),
      )
    } finally {
      setBusy(false)
    }
  }

  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-4">
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${id}-token`}>{t('API token')}</Label>
        <Input
          id={`${id}-token`}
          type="password"
          autoComplete="new-password"
          data-1p-ignore
          data-lpignore="true"
          spellCheck={false}
          placeholder="adkp_…"
          value={token}
          onChange={(e) => setValue(e.target.value)}
          aria-invalid={error ? true : undefined}
          aria-describedby={`${id}-help${error ? ` ${id}-error` : ''}`}
          autoFocus
        />
        <p id={`${id}-help`} className="text-callout text-fg-muted">
          {tr('Create one under Settings › API tokens or with {code}. It stays in this tab only.', {
            code: <Code>adnek token create</Code>,
          })}
        </p>
      </div>
      <FormError id={`${id}-error`}>{error}</FormError>
      <div className="flex flex-wrap justify-end gap-3">
        {onBack && <Button onClick={onBack}>{t('Back')}</Button>}
        <Button type="submit" variant="primary" loading={busy}>
          {t('Sign in')}
        </Button>
      </div>
    </form>
  )
}

/**
 * "Continue with SSO": the email's verified domain finds the organization's identity provider
 * (home realm discovery). The answer never depends on whether an account exists.
 */
function SSOStep({
  email,
  setEmail,
  redirect,
  onBack,
}: {
  email: string
  setEmail: (v: string) => void
  redirect?: string
  onBack: () => void
}) {
  const id = useId()
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  function submit(e: FormEvent) {
    e.preventDefault()
    if (!email.includes('@')) {
      setError(t('Enter your work email address.'))
      return
    }
    setBusy(true)
    startSSO({ email: email.trim(), returnTo: redirect })
  }
  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-4">
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${id}-email`}>{t('Work email')}</Label>
        <Input
          id={`${id}-email`}
          type="email"
          autoComplete="username"
          autoCapitalize="off"
          spellCheck={false}
          value={email}
          onChange={(e) => setEmail(e.target.value)}
          aria-invalid={error ? true : undefined}
          aria-describedby={`${id}-help${error ? ` ${id}-error` : ''}`}
          autoFocus
        />
        <p id={`${id}-help`} className="text-callout text-fg-muted">
          {t('You continue at your organization’s identity provider.')}
        </p>
      </div>
      <FormError id={`${id}-error`}>{error}</FormError>
      <div className="flex flex-wrap justify-end gap-3">
        <Button onClick={onBack}>{t('Back')}</Button>
        <Button type="submit" variant="primary" loading={busy}>
          {t('Continue')}
        </Button>
      </div>
    </form>
  )
}

/** Quiet note while the browser solves a proof of work (the account had many failed sign-ins). */
function PoWStatus({ working }: { working: boolean }) {
  return (
    <p role="status" className="text-callout text-fg-muted empty:hidden">
      {working
        ? t(
            'This account had many failed sign-ins, so your browser runs a short security check. One moment.',
          )
        : null}
    </p>
  )
}
