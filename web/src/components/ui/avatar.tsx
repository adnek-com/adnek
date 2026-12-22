import { cva, type VariantProps } from 'class-variance-authority'
import type * as React from 'react'
import { cn } from '@/lib/utils'

const avatar = cva(
  'flex shrink-0 select-none items-center justify-center rounded-full bg-selected font-semibold tracking-[.02em] text-fg ring-1 ring-border-strong ring-inset',
  {
    variants: {
      size: {
        // Same height as a control: the account button in the bar.
        control: 'size-(--control-h) min-h-(--control-h) text-caption',
        md: 'size-8 text-caption',
        lg: 'size-12 text-body',
      },
      // Inside a `group` button (the account trigger): inverts on hover and while its menu is open.
      interactive: {
        true: 'group-hover:bg-fg group-hover:text-background group-hover:ring-0 group-data-[state=open]:bg-fg group-data-[state=open]:text-background group-data-[state=open]:ring-0',
        false: '',
      },
    },
    defaultVariants: { size: 'md', interactive: false },
  },
)

/** The initials of a person (or "API" for a token). Decorative: the name is always next to it. */
export function Avatar({
  size,
  interactive,
  className,
  ...props
}: Omit<React.ComponentProps<'span'>, 'children'> &
  VariantProps<typeof avatar> & { children: string }) {
  return (
    <span aria-hidden="true" className={cn(avatar({ size, interactive }), className)} {...props} />
  )
}

/** Up to two initials from a name, else the email (the Avatar text). */
export function initials(name: string, email: string): string {
  const parts = (name || email.split('@')[0] || '').split(/[\s._-]+/).filter(Boolean)
  const first = parts[0]?.[0] ?? '?'
  const last = parts.length > 1 ? (parts[parts.length - 1]?.[0] ?? '') : ''
  return (first + last).toUpperCase()
}
