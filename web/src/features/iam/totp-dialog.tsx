import { useQueryClient } from '@tanstack/react-query'
import { Copy, Download } from 'lucide-react'
import { useEffect, useId, useRef, useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code-block'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { CheckRow, Field, Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { ApiError } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import { copyText } from '@/lib/clipboard'
import { t } from '@/lib/i18n'
import { beginTotp, confirmTotp, errorText, regenerateRecoveryCodes } from './api'
import { encodeQr, qrPath } from './qr'
import { ReauthGate } from './reauth-dialog'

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
export function TotpDialog({ email, onClose }: { email: string; onClose: () => void }) {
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
      void qc.invalidateQueries({ queryKey: keys.me() })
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
                    <button type="button" className="link" onClick={begin}>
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
export function RegenerateCodesDialog({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient()
  const [codes, setCodes] = useState<string[]>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  async function run() {
    setBusy(true)
    setError(undefined)
    try {
      setCodes((await regenerateRecoveryCodes()).recovery_codes)
      void qc.invalidateQueries({ queryKey: keys.me() })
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
