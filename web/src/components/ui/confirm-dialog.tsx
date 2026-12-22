import type * as React from 'react'
import { useState } from 'react'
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

/**
 * Confirmation for destructive or sensitive actions (§8 rule 6: the title repeats the object).
 * Shows the API error inside the dialog and stays open until the action succeeds.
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
  /** Focus after closing (§5.2: after delete, the next row); default: back to the invoker. */
  onCloseAutoFocus?: (e: Event) => void
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  async function run() {
    setBusy(true)
    setError(undefined)
    try {
      await onConfirm()
      onOpenChange(false)
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        if (!o) setError(undefined)
        onOpenChange(o)
      }}
    >
      <DialogContent role="alertdialog" hideClose onCloseAutoFocus={onCloseAutoFocus}>
        {/* Step-up (§5.4) replaces the alert's body instead of opening a second modal. */}
        <ReauthGate>
          <DialogHeader>
            <DialogTitle>{title}</DialogTitle>
            {description && <DialogDescription>{description}</DialogDescription>}
          </DialogHeader>
          {children}
          {disabled && <Banner tone="warning">{disabled}</Banner>}
          {error && <Banner tone="danger">{error}</Banner>}
          <DialogFooter>
            <Button autoFocus onClick={() => onOpenChange(false)}>
              {t('Cancel')}
            </Button>
            <Button
              variant={danger ? 'danger' : 'primary'}
              loading={busy}
              disabled={!!disabled}
              onClick={() => void run()}
            >
              {confirm}
            </Button>
          </DialogFooter>
        </ReauthGate>
      </DialogContent>
    </Dialog>
  )
}
