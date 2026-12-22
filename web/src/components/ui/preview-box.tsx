import type { ReactNode } from 'react'
import { t } from '@/lib/i18n'
import { Button } from './button'

/**
 * The live "what would this have matched" box of the editors: "Counting…" while the query runs, a
 * named error with retry when it fails (never the exception text).
 */
export function PreviewBox({
  title,
  counting,
  error,
  onRetry,
  children,
  below,
}: {
  title: string
  counting: boolean
  error: boolean
  onRetry: () => void
  /** The figure line (announced when it changes). */
  children: ReactNode
  /** Chart under the figure. */
  below?: ReactNode
}) {
  return (
    <section aria-label={t('Preview')} className="flex flex-col gap-2 rounded-md bg-subtle p-3">
      <p className="text-callout text-fg-muted">{title}</p>
      <p aria-live="polite" className="text-body text-fg tabular-nums">
        {error ? (
          <span className="text-danger">{t('The preview couldn’t load.')}</span>
        ) : counting ? (
          <span className="text-fg-muted">{t('Counting…')}</span>
        ) : (
          children
        )}
      </p>
      {error && (
        <Button variant="link" size="sm" className="self-start" onClick={onRetry}>
          {t('Try again')}
        </Button>
      )}
      {!error && below}
    </section>
  )
}
