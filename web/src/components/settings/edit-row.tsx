import { AlertCircle } from 'lucide-react'
import { cloneElement, type ReactElement, useId } from 'react'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'

/**
 * A 44 px form row: label (+ description) left, control right; the inline error under the control.
 * Dirty fields get a `--fg` border and "Edited" in their description (settings.md §6).
 */
export function EditRow({
  label,
  helper,
  error,
  edited,
  children,
}: {
  label: string
  helper?: string
  error?: string
  edited: boolean
  children: ReactElement<{ className?: string }>
}) {
  const id = useId()
  const describedBy = [helper && `${id}-help`, error && `${id}-error`, edited && `${id}-edited`]
    .filter(Boolean)
    .join(' ')
  return (
    <div className="grid grid-cols-[minmax(0,1fr)_min(var(--set-control),50%)] items-center gap-x-6 gap-y-1 border-t px-(--card-p) py-2 first:border-t-0 max-sm:grid-cols-1">
      <div className="flex min-w-0 flex-col">
        <label htmlFor={id} className={cn('text-body text-fg', helper && 'font-medium')}>
          {label}
        </label>
        {helper && (
          <span id={`${id}-help`} className="text-callout text-fg-muted">
            {helper}
          </span>
        )}
      </div>
      {cloneElement(children as ReactElement<Record<string, unknown>>, {
        id,
        'aria-invalid': error ? true : undefined,
        'aria-describedby': describedBy || undefined,
        className: cn(children.props.className, edited && !error && 'border-fg'),
      })}
      {edited && (
        <span id={`${id}-edited`} className="sr-only">
          {t('Edited')}
        </span>
      )}
      {error && (
        <p
          id={`${id}-error`}
          role="alert"
          className="col-start-2 flex items-start gap-1.5 text-callout text-danger max-sm:col-start-1"
        >
          <AlertCircle aria-hidden="true" className="mt-0.5 size-3.5 shrink-0" />
          {error}
        </p>
      )}
    </div>
  )
}
