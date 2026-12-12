import { AlertTriangle } from 'lucide-react'
import type * as React from 'react'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'

export type EmptyStateSize = 'inline' | 'page' | 'note'

type Common = {
  title: string
  /** One sentence. */
  children?: React.ReactNode
  className?: string
}

/** Inside a card or table with zero rows, or a failed one (`error`). Never an action (D8). */
type InlineProps = Common & {
  size?: 'inline'
  error?: boolean
  /** Error only: renders a "Try again" text button. */
  onRetry?: () => void
  /** Error only: technical details in a collapsed "Details". */
  details?: string
  /** An optional text link. */
  link?: React.ReactNode
  action?: never
}

/** A module never used. ONE secondary action, never the head-row primary (D8). */
type PageProps = Common & {
  size: 'page'
  error?: boolean
  action?: React.ReactNode
  link?: never
  onRetry?: never
  details?: never
}

/** Every card of a view would be empty (Realtime at 0). */
type NoteProps = Common & { size: 'note'; error?: never; action?: never; link?: never }

export type EmptyStateProps = InlineProps | PageProps | NoteProps

/**
 * ui-refinement-v3 §2.7: no icon (D10), left-aligned.
 * - `inline`: inside a card or table with zero rows. One line + an optional sentence and text link,
 *   at the card inset, vertically centred in 120 px (3 × 40). No action (D8).
 * - `page`: a module never used. No card frame, aligned with the h1, max 40rem, ≤ 160 px. At most
 *   one secondary `action` that differs from the head-row primary (D8).
 * - `note`: every card of a view would be empty (Realtime at 0). One muted line, 64 px, no card.
 * - `error` (with inline): a 16 px AlertTriangle, role="alert", "Try again"; technical details only
 *   in a collapsed <details>. Copy names the object, never exception text.
 */
export function EmptyState(props: EmptyStateProps) {
  const { title, children, className } = props
  if (props.size === 'note') {
    return (
      <p
        className={cn(
          'flex min-h-16 items-center text-callout text-fg-muted',
          // A note has no title of its own: the title is the line.
          className,
        )}
      >
        {title}
        {children ? <> {children}</> : null}
      </p>
    )
  }
  if (props.size === 'page') {
    return (
      <div
        role={props.error ? 'alert' : undefined}
        className={cn('flex max-w-(--set-form) flex-col items-start gap-1 py-6', className)}
      >
        <h2 className="text-title2 text-fg">{title}</h2>
        {children && <div className="text-callout text-fg-muted">{children}</div>}
        {props.action && <div className="mt-3">{props.action}</div>}
      </div>
    )
  }
  const { error = false, onRetry, details, link } = props
  return (
    <div
      role={error ? 'alert' : undefined}
      className={cn(
        'flex min-h-30 flex-col items-start justify-center gap-1 px-(--card-p) py-3 text-left',
        className,
      )}
    >
      <p className="flex items-center gap-2 text-body font-medium text-fg">
        {error && <AlertTriangle aria-hidden="true" className="size-4 shrink-0 text-danger" />}
        {title}
      </p>
      {children && <div className="text-callout text-fg-muted">{children}</div>}
      {(link || (error && onRetry)) && (
        <div className="flex flex-wrap items-center gap-3 text-callout">
          {error && onRetry && (
            <button
              type="button"
              onClick={onRetry}
              className="hit-area rounded-sm font-medium text-fg underline decoration-border-input underline-offset-[3px] hover:decoration-fg"
            >
              {t('Try again')}
            </button>
          )}
          {link}
        </div>
      )}
      {error && details && (
        <details className="text-caption text-fg-subtle">
          <summary className="cursor-pointer">{t('Details')}</summary>
          <p className="mt-1 font-mono break-all">{details}</p>
        </details>
      )}
    </div>
  )
}
