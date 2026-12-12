import { cva, type VariantProps } from 'class-variance-authority'
import type * as React from 'react'
import { cn } from '@/lib/utils'

/** §6 Badge: statuses only (deltas use <Delta>). Text on tint ≥ 4.5:1 in both themes. */
const badgeVariants = cva(
  'inline-flex min-h-5 items-center gap-1 rounded-sm px-1.5 text-caption tabular-nums whitespace-nowrap [&_svg]:size-3 [&_svg]:shrink-0',
  {
    variants: {
      variant: {
        neutral: 'bg-muted text-fg-muted',
        success: 'bg-success-subtle text-success',
        warning: 'bg-warning-subtle text-warning-subtle-fg',
        danger: 'bg-danger-subtle text-danger',
        info: 'bg-info-subtle text-info',
      },
    },
    defaultVariants: { variant: 'neutral' },
  },
)

export function Badge({
  className,
  variant,
  ...props
}: React.ComponentProps<'span'> & VariantProps<typeof badgeVariants>) {
  return (
    <span
      className={cn(
        badgeVariants({ variant }),
        // Increase contrast: tints become the card color, so give them a border.
        'contrast-more:border contrast-more:border-current',
        className,
      )}
      {...props}
    />
  )
}
