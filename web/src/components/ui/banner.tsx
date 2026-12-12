import { AlertCircle, AlertTriangle, CheckCircle2, Info, X } from 'lucide-react'
import type * as React from 'react'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'

// v3 §2.9 / D19: status borders are the static --*-border tokens, never a runtime mix.
const tones = {
  info: { icon: Info, box: 'bg-info-subtle border-info-border', fg: 'text-info' },
  success: {
    icon: CheckCircle2,
    box: 'bg-success-subtle border-success-border',
    fg: 'text-success',
  },
  warning: {
    icon: AlertTriangle,
    box: 'bg-warning-subtle border-warning-border',
    fg: 'text-warning-subtle-fg',
  },
  danger: { icon: AlertCircle, box: 'bg-danger-subtle border-danger-border', fg: 'text-danger' },
} as const

/** §6 Inline banner: under the toolbar or inside a card. Dismissible only when not critical. */
export function Banner({
  tone = 'info',
  children,
  action,
  onDismiss,
  className,
}: {
  tone?: keyof typeof tones
  children: React.ReactNode
  action?: React.ReactNode
  onDismiss?: () => void
  className?: string
}) {
  const item = tones[tone]
  const Icon = item.icon
  return (
    <div
      role={tone === 'danger' ? 'alert' : 'status'}
      className={cn(
        'flex items-start gap-2 rounded-md border px-3 py-2 text-callout text-fg contrast-more:border-current',
        item.box,
        className,
      )}
    >
      <Icon aria-hidden="true" className={cn('mt-px size-4 shrink-0', item.fg)} />
      <div className="min-w-0 flex-1">{children}</div>
      {action}
      {onDismiss && (
        <button
          type="button"
          onClick={onDismiss}
          aria-label={t('Dismiss')}
          className="hit-area inline-flex size-5 items-center justify-center rounded-sm text-fg-muted hover:text-fg"
        >
          <X aria-hidden="true" className="size-3.5" />
        </button>
      )}
    </div>
  )
}
