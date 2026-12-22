import { useQueryClient } from '@tanstack/react-query'
import { Building2, KeyRound } from 'lucide-react'
import type * as React from 'react'
import { type FormEvent, useEffect, useRef, useState } from 'react'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogStepHidden,
  DialogTitle,
} from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/input'
import { ApiError } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import { t } from '@/lib/i18n'
import { errorText, reauthWithPasskey, reauthWithPassword, useMe } from './api'
import { registerReauth } from './reauth'
import { startSSO } from './sso-start'
import { isPasskeyCancel, passkeysSupported } from './webauthn'

/* settings.md §5.4 "Reauthentication": a step inside the current dialog or sheet, never a second
   modal. Wrap the body of a dialog whose action may hit withReauth in <ReauthGate>; outside
   dialogs (inline commits) the app-wide <ReauthHost> asks in its own dialog. */

/** Registers a confirmer while mounted; `step` is the inline "Confirm it's you" while asked. */
export function useReauthStep(): { step: React.ReactNode | null } {
  const [pending, setPending] = useState(false)
  const resolve = useRef<(ok: boolean) => void>(undefined)
  useEffect(() => {
    const off = registerReauth(
      () =>
        new Promise<boolean>((r) => {
          resolve.current?.(false)
          resolve.current = r
          setPending(true)
        }),
    )
    return () => {
      off()
      // Closing the dialog mid-step cancels the original action.
      resolve.current?.(false)
      resolve.current = undefined
    }
  }, [])
  const finish = (ok: boolean) => {
    setPending(false)
    resolve.current?.(ok)
    resolve.current = undefined
  }
  return {
    step: pending ? (
      <ReauthStep onDone={() => finish(true)} onCancel={() => finish(false)} />
    ) : null,
  }
}

/**
 * The dialog/sheet body that may need step-up: on reauth_required it is hidden (kept mounted, so
 * its fields and the pending action survive) and "Confirm it's you" shows in its place; on success
 * the original action continues.
 */
export function ReauthGate({ children }: { children: React.ReactNode }) {
  const { step } = useReauthStep()
  return (
    <>
      <div className="contents" hidden={!!step}>
        <DialogStepHidden.Provider value={!!step}>{children}</DialogStepHidden.Provider>
      </div>
      {step}
    </>
  )
}

/** App-wide fallback for actions outside dialogs (inline role change, toggles). */
export function ReauthHost() {
  const [open, setOpen] = useState(false)
  const resolve = useRef<(ok: boolean) => void>(undefined)
  useEffect(
    () =>
      registerReauth(
        () =>
          new Promise<boolean>((r) => {
            resolve.current?.(false)
            resolve.current = r
            setOpen(true)
          }),
      ),
    [],
  )
  const finish = (ok: boolean) => {
    setOpen(false)
    resolve.current?.(ok)
    resolve.current = undefined
  }
  return (
    <Dialog open={open} onOpenChange={(o) => !o && finish(false)}>
      {open && (
        <DialogContent size="md">
          <ReauthStep onDone={() => finish(true)} onCancel={() => finish(false)} />
        </DialogContent>
      )}
    </Dialog>
  )
}

/**
 * "Confirm it's you" (step-up): passkey first, then password (+ authenticator code).
 * Renders header, body and footer for the surrounding dialog or sheet. Esc goes back (cancels).
 */
export function ReauthStep({ onDone, onCancel }: { onDone: () => void; onCancel: () => void }) {
  const qc = useQueryClient()
  const user = useMe().data?.user
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState<'passkey' | 'password'>()
  const withPasskey = !!user?.passkeys && passkeysSupported()
  const withPassword = user?.has_password ?? true

  async function run(kind: 'passkey' | 'password', fn: () => Promise<unknown>) {
    setBusy(kind)
    setError(undefined)
    try {
      await fn()
      await qc.invalidateQueries({ queryKey: keys.me(), exact: true })
      onDone()
    } catch (e) {
      if (isPasskeyCancel(e)) setError(t('The passkey prompt was closed. Try again.'))
      else if (e instanceof ApiError && e.status === 401)
        setError(t('That didn’t match. Check your password and code.'))
      else setError(errorText(e))
    } finally {
      setBusy(undefined)
    }
  }

  function submit(e: FormEvent) {
    e.preventDefault()
    if (!password) {
      setError(t('Enter your password.'))
      return
    }
    void run('password', () => reauthWithPassword(password, user?.totp ? code : undefined))
  }

  return (
    // biome-ignore lint/a11y/noStaticElementInteractions: Esc inside the step only goes back a step.
    <div
      className="contents"
      onKeyDown={(e) => {
        if (e.key !== 'Escape') return
        e.stopPropagation()
        onCancel()
      }}
    >
      <DialogHeader>
        <DialogTitle>{t('Confirm it’s you')}</DialogTitle>
        <DialogDescription>
          {t('This change needs a recent sign-in. You won’t be asked again for 10 minutes.')}
        </DialogDescription>
      </DialogHeader>
      {withPasskey && (
        <Button
          variant={withPassword ? 'secondary' : 'primary'}
          loading={busy === 'passkey'}
          onClick={() => void run('passkey', reauthWithPasskey)}
          autoFocus
        >
          <KeyRound aria-hidden="true" />
          {t('Confirm with a passkey')}
        </Button>
      )}
      {user?.auth_method === 'sso' && (
        <Button
          variant={withPassword || withPasskey ? 'secondary' : 'primary'}
          onClick={() =>
            startSSO({
              reauth: true,
              returnTo: window.location.pathname + window.location.search,
            })
          }
        >
          <Building2 aria-hidden="true" />
          {t('Confirm with single sign-on')}
        </Button>
      )}
      {withPassword ? (
        <form onSubmit={submit} noValidate className="flex flex-col gap-4">
          <Field label={t('Password')} error={error && !user?.totp ? error : undefined}>
            <Input
              type="password"
              autoComplete="current-password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              autoFocus={!withPasskey}
            />
          </Field>
          {user?.totp && (
            <Field label={t('Authenticator code')} error={error}>
              <Input
                inputMode="numeric"
                autoComplete="one-time-code"
                pattern="[0-9 ]*"
                maxLength={7}
                value={code}
                onChange={(e) => setCode(e.target.value)}
              />
            </Field>
          )}
          <DialogFooter>
            <Button onClick={onCancel}>{t('Cancel')}</Button>
            <Button type="submit" variant="primary" loading={busy === 'password'}>
              {t('Continue')}
            </Button>
          </DialogFooter>
        </form>
      ) : (
        <>
          {error && (
            <p role="alert" className="text-callout text-danger">
              {error}
            </p>
          )}
          <DialogFooter>
            <Button onClick={onCancel}>{t('Cancel')}</Button>
          </DialogFooter>
        </>
      )}
    </div>
  )
}
