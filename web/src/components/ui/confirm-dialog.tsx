import type * as React from 'react'
import { useId, useState } from 'react'
import { errorText } from '@/features/iam/api'
import { ReauthGate } from '@/features/iam/reauth-dialog'
import { t } from '@/lib/i18n'
import { Banner } from './banner'
import { Button } from './button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from './dialog'
import { Field, Input } from './input'

/**
 * Confirmation for destructive or sensitive actions (§8 rule 6: the title repeats the object).
 * Shows the API error inside the dialog and stays open until the action succeeds.
 * `typed`: the text the user must type to enable the action (deletes that can't be undone).
 */
export function ConfirmDialog({
  open,
  onOpenChange,
  title,
  description,
  confirm,
  danger = true,
  onConfirm,
  children,
  disabled,
  typed,
  onCloseAutoFocus,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: string
  description?: React.ReactNode
  confirm: string
  danger?: boolean
  onConfirm: () => Promise<unknown>
  children?: React.ReactNode
  /** Reason the action is unavailable (shown, confirm button disabled). */
  disabled?: string
  typed?: string
  /** Focus after closing (§5.2: after delete, the next row); default: back to the invoker. */
  onCloseAutoFocus?: (e: Event) => void
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [input, setInput] = useState('')
  const form = useId()
  const matches = typed === undefined || input.trim() === typed
  function close(o: boolean) {
    if (!o && busy) return
    if (!o) {
      setError(undefined)
      setInput('')
    }
    onOpenChange(o)
  }
  async function run() {
    if (!matches || busy || disabled) return
    setBusy(true)
    setError(undefined)
    try {
      await onConfirm()
      setInput('')
      onOpenChange(false)
    } catch (e) {
      // A cancelled step-up is the user's choice, not an error.
      if ((e as { type?: string }).type !== 'reauth_cancelled') setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent role="alertdialog" hideClose onCloseAutoFocus={onCloseAutoFocus}>
        {/* Step-up (§5.4) replaces the alert's body instead of opening a second modal. */}
        <ReauthGate>
          <DialogHeader>
            <DialogTitle>{title}</DialogTitle>
            {description && <DialogDescription>{description}</DialogDescription>}
          </DialogHeader>
          {children}
          {typed !== undefined && (
            <form
              id={form}
              onSubmit={(e) => {
                e.preventDefault()
                void run()
              }}
            >
              <Field label={t('Type “{name}” to confirm', { name: typed })}>
                <Input
                  value={input}
                  onChange={(e) => setInput(e.target.value)}
                  inputMode={/^\d+$/.test(typed) ? 'numeric' : undefined}
                  autoComplete="off"
                  autoCapitalize="off"
                  spellCheck={false}
                  autoFocus
                />
              </Field>
            </form>
          )}
          {disabled && <Banner tone="warning">{disabled}</Banner>}
          {error && <Banner tone="danger">{error}</Banner>}
          <DialogFooter>
            <Button autoFocus={typed === undefined} disabled={busy} onClick={() => close(false)}>
              {t('Cancel')}
            </Button>
            <Button
              type={typed === undefined ? 'button' : 'submit'}
              form={typed === undefined ? undefined : form}
              variant={danger ? 'danger' : 'primary'}
              loading={busy}
              disabled={!!disabled || !matches}
              onClick={typed === undefined ? () => void run() : undefined}
            >
              {confirm}
            </Button>
          </DialogFooter>
        </ReauthGate>
      </DialogContent>
    </Dialog>
  )
}
