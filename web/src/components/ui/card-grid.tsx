import * as React from 'react'
import { cn } from '@/lib/utils'

/** ui-refinement-v3 §2.4: the only row layouts on report and dashboard pages. */
export type GridLayout = '12' | '8-4' | '4-8' | '6-6' | '4-4-4'

const parts: Record<GridLayout, number> = { '12': 1, '8-4': 2, '4-8': 2, '6-6': 2, '4-4-4': 3 }

// Collapse by the page container (@container/page), never by the viewport:
// ≥ 64rem the declared layout on 12 columns; 48–64rem 4-4-4 → 6-6 + 12; below everything is 12.
const layoutClass: Record<GridLayout, string> = {
  '12': '',
  '8-4':
    '@min-[64rem]/page:grid-cols-12 @min-[64rem]/page:[&>:nth-child(1)]:col-span-8 @min-[64rem]/page:[&>:nth-child(2)]:col-span-4',
  '4-8':
    '@min-[64rem]/page:grid-cols-12 @min-[64rem]/page:[&>:nth-child(1)]:col-span-4 @min-[64rem]/page:[&>:nth-child(2)]:col-span-8',
  '6-6': '@min-[64rem]/page:grid-cols-12 @min-[64rem]/page:*:col-span-6',
  '4-4-4':
    '@min-[48rem]/page:@max-[64rem]/page:grid-cols-2 @min-[48rem]/page:@max-[64rem]/page:[&>:nth-child(3)]:col-span-2 @min-[64rem]/page:grid-cols-12 @min-[64rem]/page:*:col-span-4',
}

/**
 * One row of cards (§2.4). The children count must equal the layout's part count. Cards stretch to
 * the tallest sibling (Card is a flex column with a pinned footer). Needs a `<Page>` ancestor.
 */
export function CardGrid({
  layout,
  className,
  children,
}: {
  layout: GridLayout
  className?: string
  children: React.ReactNode
}) {
  if (import.meta.env.DEV) {
    const n = React.Children.toArray(children).length
    if (n !== parts[layout])
      console.error(`CardGrid layout "${layout}" expects ${parts[layout]} children, got ${n}.`)
  }
  return (
    <div
      data-layout={layout}
      className={cn('grid grid-cols-1 items-stretch gap-4', layoutClass[layout], className)}
    >
      {children}
    </div>
  )
}

/** Vertical stack with the page rhythm (gap 16): rows of CardGrid and single cards. */
export function Stack({ className, children }: { className?: string; children: React.ReactNode }) {
  return <div className={cn('flex flex-col gap-4', className)}>{children}</div>
}
