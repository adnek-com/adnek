import type * as React from 'react'
import { useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { formatRelativeTime } from '@/lib/format'
import { t } from '@/lib/i18n'
import { currentLocale } from '@/lib/locale'
import { errorText } from './api'
import { ReauthGate } from './reauth-dialog'

/** "3 min ago" with the absolute time as title; "Never" for null. */
export function RelTime({ iso, never = t('Never') }: { iso?: string | null; never?: string }) {
  if (!iso) return <span className="text-fg-subtle">{never}</span>
  const d = new Date(iso)
  const secs = (Date.now() - d.getTime()) / 1000
  const abs = new Intl.DateTimeFormat(currentLocale().locale, {
    dateStyle: 'medium',
    timeStyle: 'short',
  }).format(d)
  return (
    <time dateTime={iso} title={abs}>
      {secs >= 0 ? formatRelativeTime(secs) : `until ${abs}`}
    </time>
  )
}

/** Absolute date, e.g. "Mar 10, 2027". */
export const formatDate = (iso?: string | null) =>
  iso
    ? new Intl.DateTimeFormat(currentLocale().locale, { dateStyle: 'medium' }).format(new Date(iso))
    : '–'

export function initials(name: string, email: string): string {
  const parts = (name || email.split('@')[0] || '').split(/[\s._-]+/).filter(Boolean)
  const first = parts[0]?.[0] ?? '?'
  const last = parts.length > 1 ? (parts[parts.length - 1]?.[0] ?? '') : ''
  return (first + last).toUpperCase()
}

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

/** 44 px row whose whole surface is the switch's label (touch target), as in Settings › Keyboard. */
export function SwitchRow({
  id,
  label,
  description,
  checked,
  onChange,
  disabled,
  bare = false,
}: {
  id: string
  label: string
  description?: React.ReactNode
  checked: boolean
  onChange: (v: boolean) => void
  disabled?: boolean
  /** In a form or dialog (not a card list): no inset, no rule (m17). */
  bare?: boolean
}) {
  return (
    <label
      htmlFor={id}
      className={
        bare
          ? 'flex min-h-11 cursor-pointer items-center justify-between gap-6 has-disabled:cursor-not-allowed'
          : 'flex min-h-11 cursor-pointer items-center justify-between gap-6 border-t px-(--card-p) py-2 first:border-t-0 has-disabled:cursor-not-allowed'
      }
    >
      <span className="flex min-w-0 flex-col">
        <span className="text-body font-medium text-fg">{label}</span>
        {description && (
          <span id={`${id}-desc`} className="text-callout text-fg-muted">
            {description}
          </span>
        )}
      </span>
      <input
        id={id}
        type="checkbox"
        role="switch"
        aria-checked={checked}
        aria-describedby={description ? `${id}-desc` : undefined}
        checked={checked}
        disabled={disabled}
        onChange={(e) => onChange(e.target.checked)}
        className="h-6 w-10 shrink-0 cursor-pointer appearance-none rounded-full border border-border-input bg-muted transition-colors duration-150 before:block before:size-5 before:translate-x-0 before:rounded-full before:bg-card before:shadow-xs before:transition-transform checked:border-primary checked:bg-primary checked:before:translate-x-4 disabled:cursor-not-allowed disabled:opacity-50 motion-reduce:transition-none motion-reduce:before:transition-none"
      />
    </label>
  )
}

/** Plain checkbox with label and optional description, 44 px touch row. */
export function CheckRow({
  id,
  label,
  description,
  checked,
  onChange,
  disabled,
}: {
  id: string
  label: React.ReactNode
  description?: React.ReactNode
  checked: boolean
  onChange: (v: boolean) => void
  disabled?: boolean
}) {
  return (
    <label
      htmlFor={id}
      className="flex min-h-11 cursor-pointer items-start gap-3 py-2 has-disabled:cursor-not-allowed has-disabled:opacity-60"
    >
      <input
        id={id}
        type="checkbox"
        checked={checked}
        disabled={disabled}
        onChange={(e) => onChange(e.target.checked)}
        aria-labelledby={`${id}-label`}
        aria-describedby={description ? `${id}-desc` : undefined}
        className="mt-0.5 size-4 shrink-0 accent-(--primary)"
      />
      <span className="flex min-w-0 flex-col">
        <span id={`${id}-label`} className="text-body text-fg">
          {label}
        </span>
        {description && (
          <span id={`${id}-desc`} className="text-callout text-fg-muted">
            {description}
          </span>
        )}
      </span>
    </label>
  )
}
