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
