import { ChevronRight } from 'lucide-react'
import type * as React from 'react'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'

/**
 * §6 Card: content layer, hairline border, no shadow. v3 §2.4: a flex column that fills its grid
 * cell; CardContent takes the free height and CardFooter is pinned to the bottom, so cards in one
 * CardGrid row have equal heights with their footers on one line.
 */
export function Card({
  className,
  clip = false,
  as: Tag = 'div',
  ...props
}: React.ComponentProps<'div'> & {
  /** A list or table frame: rows clip to the rounded corners, height follows the content. */
  clip?: boolean
  as?: 'div' | 'section'
}) {
  return (
    <Tag
      className={cn(
        'flex min-w-0 flex-col rounded-lg border bg-card text-fg',
        // A clipped frame is a list or table: it takes its content's height, a card fills its cell.
        clip ? 'overflow-clip' : 'h-full',
        className,
      )}
      {...props}
    />
  )
}

export function CardHeader({ className, ...props }: React.ComponentProps<'div'>) {
  return (
    <div
      className={cn(
        'flex min-h-11 flex-wrap items-center justify-between gap-x-4 gap-y-2 px-(--card-p) pt-3',
        className,
      )}
      {...props}
    />
  )
}

export function CardTitle({
  className,
  as: Tag = 'h2',
  ...props
}: React.ComponentProps<'h2'> & { as?: 'h2' | 'h3' }) {
  return <Tag className={cn('text-title2 text-fg', className)} {...props} />
}

export function CardContent({ className, ...props }: React.ComponentProps<'div'>) {
  return <div className={cn('flex-1 px-(--card-p) pt-3 pb-(--card-p)', className)} {...props} />
}

/**
 * Pinned to the card's bottom with a top hairline: "Show all …›", legends, attributions, pagination
 * and card-level footnotes (pass `text-callout font-normal text-fg-muted` for a footnote).
 */
export function CardFooter({ className, children, ...props }: React.ComponentProps<'div'>) {
  return (
    <div
      className={cn(
        'mt-auto flex items-center border-t px-(--card-p) py-3 text-body font-medium text-fg [&_svg]:size-3.5',
        className,
      )}
      {...props}
    >
      {children}
    </div>
  )
}

export function ShowAll({ children = t('Show all') }: { children?: React.ReactNode }) {
  return (
    <span className="inline-flex items-center gap-1">
      {children}
      <ChevronRight aria-hidden="true" />
    </span>
  )
}
