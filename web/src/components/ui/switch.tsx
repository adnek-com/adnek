import type * as React from 'react'
import { cn } from '@/lib/utils'

/**
 * §6 Switch: a native checkbox with role="switch" (keyboard, forms and label clicks for free).
 * Pass `checked`, `onChange` and an `id` or a wrapping `<label>`; the 44 px row is the caller's.
 */
export function Switch({
  className,
  checked,
  ...props
}: Omit<React.ComponentProps<'input'>, 'type' | 'role'>) {
  return (
    <input
      type="checkbox"
      role="switch"
      aria-checked={checked}
      checked={checked}
      className={cn(
        'h-6 w-10 shrink-0 cursor-pointer appearance-none rounded-full border border-border-input bg-muted transition-colors duration-(--duration-base) ease-(--ease-out)',
        'before:block before:size-5 before:translate-x-0 before:rounded-full before:bg-card before:shadow-xs before:transition-transform before:duration-(--duration-base) before:ease-(--ease-out)',
        'checked:border-primary checked:bg-primary checked:before:translate-x-4',
        'disabled:cursor-not-allowed disabled:opacity-50 motion-reduce:transition-none motion-reduce:before:transition-none',
        className,
      )}
      {...props}
    />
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
      <Switch
        id={id}
        aria-describedby={description ? `${id}-desc` : undefined}
        checked={checked}
        disabled={disabled}
        onChange={(e) => onChange(e.target.checked)}
      />
    </label>
  )
}
