import * as React from 'react'
import { cn } from '@/lib/utils'

export type PageWidth = 'report' | 'wide'

export const PageContext = React.createContext<{ width: PageWidth } | null>(null)

/**
 * ui-refinement-v3 §2.1: one container per page. The head row (Toolbar), lede, banners, toolbars and
 * content all share its edges. `report` fills the page column; `wide` is max 72rem, centred.
 * Declares `@container/page`: CardGrid and the settings templates collapse by this width.
 */
export function Page({
  width = 'report',
  className,
  children,
}: {
  width?: PageWidth
  className?: string
  children: React.ReactNode
}) {
  const ctx = React.useMemo(() => ({ width }), [width])
  return (
    <PageContext.Provider value={ctx}>
      <div
        data-page={width}
        className={cn(
          '@container/page w-full',
          width === 'wide' && 'mx-auto max-w-(--page-wide)',
          className,
        )}
      >
        {children}
      </div>
    </PageContext.Provider>
  )
}
