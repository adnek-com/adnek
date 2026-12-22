import { AlertCircle } from 'lucide-react'
import * as React from 'react'
import { cn } from '@/lib/utils'

/** §6 Input: control-border ≥ 3:1, ring on focus, red border + message when invalid. */
export function Input({ className, ...props }: React.ComponentProps<'input'>) {
  return (
    <input
      className={cn(
        'min-h-(--control-h) w-full min-w-0 rounded-md border border-border-input bg-card px-2.5 text-body text-fg',
        'disabled:cursor-not-allowed disabled:opacity-50',
        'aria-invalid:border-danger',
        className,
      )}
      {...props}
    />
  )
}

/** Multi-line Input: same border, ring and disabled style; monospace for pasted keys, origins, markdown. */
export function Textarea({
  className,
  mono = false,
  ...props
}: React.ComponentProps<'textarea'> & { mono?: boolean }) {
  return (
    <textarea
      className={cn(
        'w-full min-w-0 rounded-md border border-border-input bg-card px-2.5 py-2 text-body text-fg',
        mono && 'font-mono text-callout',
        'disabled:cursor-not-allowed disabled:opacity-50',
        'aria-invalid:border-danger',
        className,
      )}
      {...props}
    />
  )
}

export function Label({ className, ...props }: React.ComponentProps<'label'>) {
  // biome-ignore lint/a11y/noLabelWithoutControl: htmlFor is passed by the caller.
  return <label className={cn('text-headline text-fg', className)} {...props} />
}

/**
 * Label + control + helper/error, wired with ids. The child gets id (unless it has one), aria-invalid
 * and aria-describedby (added to its own) injected.
 */
export function Field({
  label,
  helper,
  error,
  children,
  className,
}: {
  label: React.ReactNode
  helper?: React.ReactNode
  error?: React.ReactNode
  children: React.ReactElement<Record<string, unknown>>
  className?: string
}) {
  const autoId = React.useId()
  // The control keeps its own id and descriptions; the helper is described only while it is shown.
  const own = children.props as { id?: string; 'aria-describedby'?: string }
  const id = own.id ?? autoId
  const describedBy = [
    own['aria-describedby'],
    helper && !error ? `${id}-help` : '',
    error ? `${id}-error` : '',
  ]
    .filter(Boolean)
    .join(' ')
  return (
    <div className={cn('flex flex-col gap-1.5', className)}>
      <Label htmlFor={id}>{label}</Label>
      {React.cloneElement(children, {
        id,
        'aria-invalid': error ? true : undefined,
        'aria-describedby': describedBy || undefined,
      })}
      {helper && !error && (
        <p id={`${id}-help`} className="text-callout text-fg-muted">
          {helper}
        </p>
      )}
      {error && (
        <p
          id={`${id}-error`}
          role="alert"
          className="flex items-start gap-1.5 text-callout text-danger"
        >
          <AlertCircle aria-hidden="true" className="mt-0.5 size-3.5 shrink-0" />
          {error}
        </p>
      )}
    </div>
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
      className="flex min-h-11 cursor-pointer items-start gap-3 py-2 has-disabled:cursor-not-allowed has-disabled:opacity-50"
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
