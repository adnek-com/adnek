import * as React from 'react'
import { EmptyState } from '@/components/ui/empty-state'
import { Skeleton } from '@/components/ui/skeleton'
import { t } from '@/lib/i18n'
import { isChunkError } from '@/lib/stale-chunk'
import { cn } from '@/lib/utils'

export type PageWidth = 'report' | 'wide'

export const PageContext = React.createContext<{ width: PageWidth } | null>(null)

/**
 * One loading pattern for a page that is not there yet (route chunk, redirect, site list): the shape
 * of a report (head row, KPI strip, main chart), so the content column is never blank.
 */
export function PageSkeleton() {
  return (
    <div aria-busy="true" className="flex flex-col gap-4 pt-4">
      <Skeleton className="h-8 w-48" />
      <Skeleton className="h-28 rounded-lg" />
      <Skeleton className="h-72 rounded-lg" />
    </div>
  )
}

/** A page that crashed: a sentence and Try again, never the exception text (design-system G7). */
export function PageError({ error, onRetry }: { error: unknown; onRetry: () => void }) {
  React.useEffect(() => console.error(error), [error])
  return (
    <EmptyState
      error
      title={t("This page couldn't load")}
      // A chunk of the previous deploy: retrying fetches the same missing file, a reload the new build.
      onRetry={isChunkError(error) ? () => location.reload() : onRetry}
      className="px-0"
    >
      {t('Reload the page if it keeps happening.')}
    </EmptyState>
  )
}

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
