import { Link } from '@tanstack/react-router'
import { ChevronRight } from 'lucide-react'
import type * as React from 'react'
import { createPortal } from 'react-dom'
import { t } from '@/lib/i18n'
import { useMediaQuery } from '@/lib/media'
import { cn } from '@/lib/utils'
import { useShell } from './shell-context'

export interface Crumb {
  label: string
  /** Target of all but the last crumb. */
  link?: { to: string; params?: Record<string, string>; search?: Record<string, unknown> }
}

/**
 * navigation.md §4: the page head row (h1 or breadcrumb + the page action) and the page's scope
 * controls. ≥ 768 the scope renders into the shell bar's scope group (portal); < 768 it renders
 * once, in a row under the h1 (never duplicated and hidden with CSS, §11).
 */
export function Toolbar({
  title,
  crumbs,
  scope,
  actions,
  lede,
  banner,
  tabs,
  stack = false,
}: {
  /** Page h1 (≤ 15 characters). Ignored when crumbs are given (the last crumb is the h1). */
  title?: string
  crumbs?: Crumb[]
  /** Omitted ⇒ no scope group in the bar (v3 §2.3: only on pages the scope affects). */
  scope?: React.ReactNode
  /** Trailing. A last ghost button is pulled 8 px out, so its text ends on the content edge. */
  actions?: React.ReactNode
  /** 8 px under the head row, text-callout --fg-muted, max-width --set-form. */
  lede?: React.ReactNode
  /** Under the head row / lede, at the container's width. */
  banner?: React.ReactNode
  /** Sub-page tabs right under the head row, at the container's width (settings sections, UX-09). */
  tabs?: React.ReactNode
  /**
   * Below 48rem the title keeps its own line and the actions wrap under it (pages whose title and
   * actions don't fit side by side on a phone, e.g. an error group: long name, Resolve… and ⋯).
   */
  stack?: boolean
}) {
  const shell = useShell()
  const tablet = useMediaQuery('(min-width: 768px)')
  const scopeGroup = scope && (
    // biome-ignore lint/a11y/useSemanticElements: a labelled toolbar group, not a fieldset.
    <div role="group" aria-label={t('Scope')} className="-ml-2 flex flex-wrap items-center gap-2">
      {scope}
    </div>
  )
  return (
    <>
      {tablet && shell?.scopeSlot && scopeGroup ? createPortal(scopeGroup, shell.scopeSlot) : null}
      {/* v3 §2.3: renders inside <Page>, so the trailing action ends on the content edge. */}
      <div data-slot="page-head" className="mb-4 flex flex-col">
        <div
          className={cn(
            'flex min-h-11 items-center gap-4 pt-1',
            stack && 'max-md:flex-wrap max-md:gap-y-2',
          )}
        >
          {crumbs?.length ? (
            <nav
              aria-label={t('Breadcrumb')}
              className={cn('min-w-0 flex-1', stack && 'max-md:basis-full')}
            >
              <ol className="flex min-w-0 items-center gap-1">
                {crumbs.map((c, i) => {
                  const last = i === crumbs.length - 1
                  return (
                    <li
                      key={c.label}
                      className={
                        last ? 'flex min-w-0 items-center' : 'flex shrink-0 items-center gap-1'
                      }
                    >
                      {last ? (
                        <h1 aria-current="page" className="truncate text-title1 text-fg">
                          {c.label}
                        </h1>
                      ) : (
                        <>
                          <Link
                            {...(c.link as unknown as React.ComponentProps<typeof Link>)}
                            // Only the last crumb is the current page.
                            activeOptions={{ exact: true, includeSearch: true }}
                            className="hit-area rounded-sm text-title1 text-fg-muted hover:text-fg"
                          >
                            {c.label}
                          </Link>
                          <ChevronRight aria-hidden="true" className="size-4 text-fg-subtle" />
                        </>
                      )}
                    </li>
                  )
                })}
              </ol>
            </nav>
          ) : (
            <h1
              className={cn(
                'min-w-0 flex-1 truncate text-title1 text-fg',
                stack && 'max-md:basis-full',
              )}
            >
              {title}
            </h1>
          )}
          {actions && (
            <div className="flex shrink-0 items-center gap-2 [&>[data-variant=ghost]:last-child]:-mr-2">
              {actions}
            </div>
          )}
        </div>
        {tabs && <div className="mt-1">{tabs}</div>}
        {lede && <div className="mt-2 max-w-(--set-form) text-callout text-fg-muted">{lede}</div>}
        {!tablet && scopeGroup && <div className="pt-2 pl-2">{scopeGroup}</div>}
        {banner && <div className="mt-4">{banner}</div>}
      </div>
    </>
  )
}
