import { Tabs as T } from 'radix-ui'
import type * as React from 'react'
import { cn } from '@/lib/utils'

/** §6 Tabs (card dimension tabs). Underline, instant indicator; manual activation when tabs fetch. */
export function Tabs({ activationMode = 'manual', ...props }: React.ComponentProps<typeof T.Root>) {
  return <T.Root activationMode={activationMode} {...props} />
}

export function TabsList({ className, ...props }: React.ComponentProps<typeof T.List>) {
  return (
    <T.List
      className={cn(
        // ≥ 768: wraps. Phones: one row that scrolls sideways out to the card edges (no scrollbar),
        // never a cloud of tabs whose underline sits lines away from the table.
        'flex max-w-full gap-x-5 md:flex-wrap',
        // In a card header (flex-wrap) it takes its own line, edge to edge of the card.
        'max-md:-mx-(--card-p) max-md:max-w-none max-md:shrink-0 max-md:basis-[calc(100%+2*var(--card-p))] max-md:flex-nowrap max-md:overflow-x-auto max-md:px-(--card-p) max-md:[scrollbar-width:none]',
        className,
      )}
      {...props}
    />
  )
}

export function TabsTrigger({ className, ...props }: React.ComponentProps<typeof T.Trigger>) {
  return (
    <T.Trigger
      className={cn(
        'relative min-h-(--tab-h) shrink-0 pointer-coarse:min-h-11 pointer-coarse:min-w-11 rounded-sm px-0.5 text-body font-medium whitespace-nowrap text-fg-muted',
        'hover:text-fg focus-visible:-outline-offset-2 disabled:pointer-events-none disabled:opacity-50',
        'after:absolute after:inset-x-0 after:bottom-0 after:h-0.5 after:rounded-full after:bg-transparent',
        'data-[state=active]:text-fg data-[state=active]:after:bg-primary',
        className,
      )}
      {...props}
    />
  )
}

export function TabsContent({ className, ...props }: React.ComponentProps<typeof T.Content>) {
  return <T.Content className={cn('outline-none', className)} {...props} />
}
