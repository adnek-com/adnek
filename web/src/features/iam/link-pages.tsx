import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { type FormEvent, useEffect, useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { Field, Input } from '@/components/ui/input'
import { ApiError } from '@/lib/api/client'
import { t, tr } from '@/lib/i18n'
import {
  acceptInvitation,
  errorText,
  getInvitation,
  getMe,
  resetPassword,
  roleLabel,
  setCurrentOrg,
  verifyEmail,
} from './api'
import { AuthLayout } from './auth-layout'
import { formatDate } from './common'
import { passwordError } from './setup-wizard'

const linkClass =
  'font-medium text-fg underline decoration-border-input underline-offset-[3px] hover:decoration-fg'

const ROLE_WORDS: Record<string, string> = {
  owner: t('manage everything, including security settings'),
  admin: t('manage websites, apps, members and integrations'),
  analyst: t('see all reports and build goals, segments and dashboards'),
  viewer: t('see all reports and dashboards'),
  member: t('see the websites and apps that are shared with you'),
  billing: t('manage the plan and invoices'),
}

/** /invite?token=: org, role in plain words; accept signed in, or create the account. */
export function InvitePage({ token }: { token: string }) {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const preview = useQuery({
    queryKey: ['invitation', token],
    queryFn: () => getInvitation(token),
    retry: false,
    enabled: !!token,
  })
  const me = useQuery({ queryKey: ['me'], queryFn: getMe, retry: false })
  const [name, setName] = useState('')
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [tried, setTried] = useState(false)
  const accept = useMutation({
    mutationFn: () =>
      me.data?.user
        ? acceptInvitation(token)
        : acceptInvitation(token, { name: name.trim(), password }),
    onSuccess: (r) => {
      setCurrentOrg(r.org_id)
      qc.clear()
      navigate({ to: '/' })
    },
  })

  const inv = preview.data
  if (!token || preview.isError) {
    return (
      <AuthLayout title={t('Invitation not valid')}>
        <p className="text-body text-fg">
          {t(
            'This invitation link is wrong, expired, revoked or was already used. Ask the person who invited you for a new one.',
          )}
        </p>
        <p className="mt-4 text-body">
          <Link to="/login" className={linkClass}>
            {t('Go to sign in')}
          </Link>
        </p>
      </AuthLayout>
    )
  }
  if (!inv) return <AuthLayout title={t('Invitation')}>{null}</AuthLayout>

  const signedIn = !!me.data?.user
  const sameUser = me.data?.user?.email.toLowerCase() === inv.email.toLowerCase()
  const here = `/invite?token=${encodeURIComponent(token)}`
  const pwError = passwordError(password, confirm)
  const err = accept.error
  const errMsg =
    err instanceof ApiError && err.type === 'account_exists'
      ? t('An account with this address exists. Sign in, then open the link again.')
      : err instanceof ApiError && err.type === 'email_not_verified'
        ? t('Verify your email address first (Settings › Profile), then accept again.')
        : err
          ? errorText(err)
          : undefined

  function submit(e: FormEvent) {
    e.preventDefault()
    setTried(true)
    if (!signedIn && pwError) return
    accept.mutate()
  }

  return (
    <AuthLayout
      title={inv.org_name ? t('Join {name}', { name: inv.org_name }) : t('Join the organization')}
      subtitle={t('Invitation for {email} · valid until {expires_at}', {
        email: inv.email,
        expires_at: formatDate(inv.expires_at),
      })}
    >
      <p className="text-body text-fg">
        {tr('You’re invited as {strong}: you can', {
          strong: <strong className="font-medium">{roleLabel(inv.role)}</strong>,
        })}
        {ROLE_WORDS[inv.role] ?? t('use the organization')}.
      </p>
      {errMsg && (
        <Banner tone="danger" className="mt-4">
          {errMsg}
        </Banner>
      )}
      {signedIn && !sameUser ? (
        <Banner tone="warning" className="mt-4">
          {t(
            'You’re signed in as {email}. This invitation is for {email2}. Sign out and open the link again to accept it with that address.',
            { email: me.data?.user?.email, email2: inv.email },
          )}
        </Banner>
      ) : signedIn ? (
        <div className="mt-5 flex justify-end">
          <Button variant="primary" loading={accept.isPending} onClick={() => accept.mutate()}>
            {t('Accept invitation')}
          </Button>
        </div>
      ) : inv.account_exists ? (
        <div className="mt-5 flex flex-col gap-3">
          <p className="text-body text-fg-muted">
            {t('You already have an account. Sign in to accept.')}
          </p>
          <Button asChild variant="primary">
            <Link to="/login" search={{ redirect: here }}>
              {t('Sign in to accept')}
            </Link>
          </Button>
        </div>
      ) : (
        <form noValidate onSubmit={submit} className="mt-5 flex flex-col gap-4">
          <Field label={t('Your name')}>
            <Input
              value={name}
              onChange={(e) => setName(e.target.value)}
              autoComplete="name"
              autoFocus
            />
          </Field>
          <Field label={t('Email')}>
            <Input value={inv.email} readOnly autoComplete="username" />
          </Field>
          <Field
            label={t('Password')}
            helper={t('At least 15 characters. Add a passkey after signing in.')}
            error={tried && [...password].length < 15 ? pwError : undefined}
          >
            <Input
              type="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              autoComplete="new-password"
            />
          </Field>
          <Field
            label={t('Repeat password')}
            error={tried && [...password].length >= 15 ? pwError : undefined}
          >
            <Input
              type="password"
              value={confirm}
              onChange={(e) => setConfirm(e.target.value)}
              autoComplete="new-password"
            />
          </Field>
          <Button type="submit" variant="primary" loading={accept.isPending}>
            {t('Create account and join')}
          </Button>
        </form>
      )}
    </AuthLayout>
  )
}

/** /reset-password?token= (also the CLI's one-time account setup link). */
export function ResetPasswordPage({ token }: { token: string }) {
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [tried, setTried] = useState(false)
  const reset = useMutation({ mutationFn: () => resetPassword(token, password) })
  const pwError = passwordError(password, confirm)
  if (reset.isSuccess) {
    return (
      <AuthLayout title={t('Password saved')}>
        <p className="text-body text-fg">
          {t(
            'You were signed out everywhere. If you use an authenticator app or a passkey, sign-in still asks for it.',
          )}
        </p>
        <Button asChild variant="primary" className="mt-5 w-full">
          <Link to="/login">{t('Sign in')}</Link>
        </Button>
      </AuthLayout>
    )
  }
  const err = reset.error
  return (
    <AuthLayout title={t('Choose a new password')}>
      {err && (
        <Banner tone="danger" className="mb-4">
          {err instanceof ApiError && err.type === 'invalid_link'
            ? t(
                'This link is wrong, expired (after 30 minutes) or was already used. Request a new one on the sign-in page.',
              )
            : errorText(err)}
        </Banner>
      )}
      <form
        noValidate
        onSubmit={(e) => {
          e.preventDefault()
          setTried(true)
          if (!pwError && token) reset.mutate()
        }}
        className="flex flex-col gap-4"
      >
        <Field
          label={t('New password')}
          helper={t('At least 15 characters. A short sentence works well.')}
          error={tried && [...password].length < 15 ? pwError : undefined}
        >
          <Input
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            autoComplete="new-password"
            autoFocus
          />
        </Field>
        <Field
          label={t('Repeat password')}
          error={tried && [...password].length >= 15 ? pwError : undefined}
        >
          <Input
            type="password"
            value={confirm}
            onChange={(e) => setConfirm(e.target.value)}
            autoComplete="new-password"
          />
        </Field>
        <Button type="submit" variant="primary" loading={reset.isPending}>
          {t('Save password')}
        </Button>
      </form>
    </AuthLayout>
  )
}

/** /verify-email?token=: confirms on open (POST, so link scanners that only GET do nothing). */
export function VerifyEmailPage({ token }: { token: string }) {
  const verify = useMutation({ mutationFn: () => verifyEmail(token) })
  const { mutate } = verify
  useEffect(() => {
    if (token) mutate()
  }, [token, mutate])
  return (
    <AuthLayout
      title={verify.isSuccess ? t('Email address confirmed') : t('Confirming your email…')}
    >
      {verify.isError || !token ? (
        <Banner tone="danger">
          {t(
            'This link is wrong, expired or was already used. Request a new one under Settings › Profile.',
          )}
        </Banner>
      ) : (
        <p aria-live="polite" className="text-body text-fg">
          {verify.isSuccess ? t('Thanks. Your address is confirmed.') : t('One moment.')}
        </p>
      )}
      <p className="mt-4 text-body">
        <Link to="/" className={linkClass}>
          {t('Open adnek')}
        </Link>
      </p>
    </AuthLayout>
  )
}
