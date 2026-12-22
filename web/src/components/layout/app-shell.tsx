import { Link, useNavigate, useParams, useRouterState } from '@tanstack/react-router'
import { Activity, LayoutDashboard, LayoutList, Search } from 'lucide-react'
import type * as React from 'react'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Button, IconButton } from '@/components/ui/button'
import { lastPane } from '@/features/settings/panes'
import { type Site, useSites } from '@/lib/api/client'
import { t } from '@/lib/i18n'
import { getLastSite, resolveSite } from '@/lib/last-site'
import { useMediaQuery } from '@/lib/media'
import { useSingleKeys } from '@/lib/shortcuts'
import { cn } from '@/lib/utils'
import { AccountMenu } from './account-menu'
import { AppPalette, ShortcutsDialog } from './app-palette'
import { Ledger } from './ledger'
import { type Shell, ShellCtx } from './shell-context'
import { SiteSwitcher } from './site-switcher'

const LEDGER_KEY = 'adnek_ledger'

/** Brand: the lowercase wordmark only, no image mark (§2). Where space is tight the site name stands alone. */
export function Logo({ className }: { className?: string }) {
  return <span className={cn('text-title2 tracking-tight text-fg', className)}>adnek</span>
}

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)
const NO_SITES: Site[] = []

/** The bar width rounded down to the breakpoint it reached (544: compare unfolds, 704: Search label). */
const snapBarWidth = (px: number) => (px >= 704 ? 704 : px >= 544 ? 544 : 0)

/**
 * navigation.md §3: grid of the ledger (≥ 768, hideable with ⌘\) and the page column with one
 * sticky 52 px bar (scope · Search · rule · avatar). The document is the only scroller.
 * < 768: the bar is the top bar (mark, site switcher, avatar) + the bottom tab bar.
 */
export function AppShell({ children }: { children: React.ReactNode }) {
  const tablet = useMediaQuery('(min-width: 768px)')
  const [ledgerHidden, setLedgerHidden] = useState(() => {
    try {
      return localStorage.getItem(LEDGER_KEY) === 'hidden'
    } catch {
      return false
    }
  })
  const [palette, setPalette] = useState(false)
  const [shortcuts, setShortcuts] = useState(false)
  const [scopeSlot, setScopeSlot] = useState<HTMLElement | null>(null)
  const [barWidth, setBarWidth] = useState(1200)
  const [scrolled, setScrolled] = useState(false)
  const sentinel = useRef<HTMLDivElement>(null)
  const bar = useRef<HTMLElement>(null)
  const navigate = useNavigate()
  const params = useParams({ strict: false }) as { siteId?: string }
  const sites = useSites()
  const list = sites.data ?? NO_SITES
  const pathname = useRouterState({ select: (s) => s.location.pathname })
  const siteId = params.siteId ? Number(params.siteId) : getLastSite()
  // The same site the settings site panes use (useCurrentSite), so the switcher names it.
  const site = resolveSite(list, siteId, pathname.startsWith('/settings'))

  const toggleLedger = useCallback(() => {
    setLedgerHidden((h) => {
      try {
        localStorage.setItem(LEDGER_KEY, h ? 'shown' : 'hidden')
      } catch {
        // Storage blocked: the choice lasts for this page only.
      }
      return !h
    })
  }, [])

  // Scroll edge effect: the bar gets material + hairline once content scrolls beneath it.
  useEffect(() => {
    const el = sentinel.current
    if (!el || typeof IntersectionObserver !== 'function') return
    const io = new IntersectionObserver(([e]) => setScrolled(!e?.isIntersecting))
    io.observe(el)
    return () => io.disconnect()
  }, [])
  useEffect(() => {
    const el = bar.current
    if (!el || typeof ResizeObserver !== 'function') return
    // Snapped to the breakpoints the bar and the site toolbar use, so a resize re-renders the shell only
    // when it crosses one.
    const ro = new ResizeObserver(([e]) => setBarWidth(snapBarWidth(e?.contentRect.width ?? 1200)))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  // Modifier shortcuts: ⌘K palette, ⌘\ ledger, ⌘, settings; F6 cycles regions.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'F6') {
        const regions = ['#ledger', '#bar', '#main']
          .map((s) => document.querySelector<HTMLElement>(s))
          .filter((x): x is HTMLElement => Boolean(x))
        if (!regions.length) return
        e.preventDefault()
        const i = regions.findIndex((r) => r.contains(document.activeElement))
        const next = regions[(i + (e.shiftKey ? -1 : 1) + regions.length) % regions.length]
        next?.focus()
        return
      }
      if (!(e.metaKey || e.ctrlKey) || e.altKey) return
      const k = e.key.toLowerCase()
      if (k === 'k') {
        e.preventDefault()
        setPalette((o) => !o)
      } else if (k === '\\') {
        e.preventDefault()
        toggleLedger()
      } else if (k === ',') {
        e.preventDefault()
        const pane = lastPane()
        if (pane === 'overview') navigate({ to: '/settings' })
        else navigate({ to: '/settings/$pane', params: { pane } })
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [toggleLedger, navigate])

  const sid = site ? String(site.id) : undefined
  const goArea = (area: string) => () =>
    sid && navigate({ to: '/sites/$siteId/$area', params: { siteId: sid, area } })
  useSingleKeys({
    '?': () => setShortcuts(true),
    '/': () => {
      const ev = new Event('adnek:table-search', { cancelable: true })
      if (window.dispatchEvent(ev)) setPalette(true)
    },
    'g o': () => sid && navigate({ to: '/sites/$siteId', params: { siteId: sid } }),
    'g r': () => sid && navigate({ to: '/sites/$siteId/realtime', params: { siteId: sid } }),
    'g p': goArea('pages'),
    'g s': goArea('sources'),
    'g l': goArea('locations'),
    'g v': goArea('devices'),
    'g e': goArea('events'),
    'g a': () => navigate({ to: '/sites' }),
  })

  const showLedger = tablet && !ledgerHidden
  const shell = useMemo<Shell>(
    () => ({
      openPalette: () => setPalette(true),
      openShortcuts: () => setShortcuts(true),
      ledgerHidden,
      toggleLedger,
      scopeSlot,
      barWidth,
      sites: list,
      site,
    }),
    [ledgerHidden, toggleLedger, scopeSlot, barWidth, list, site],
  )

  return (
    <ShellCtx.Provider value={shell}>
      <a
        href="#main"
        className="sr-only z-(--z-tooltip) focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:rounded-md focus:bg-raised focus:px-3 focus:py-2 focus:shadow-floating"
      >
        {t('Skip to content')}
      </a>
      <div
        className={cn(
          // v2 V2.5: one centred frame (ledger + bar + content), capped at --frame-max.
          'mx-auto grid min-h-dvh w-full max-w-(--frame-max) items-start',
          showLedger ? 'grid-cols-[var(--ix-w)_minmax(0,1fr)]' : 'grid-cols-[minmax(0,1fr)]',
        )}
      >
        {showLedger && <Ledger sites={list} site={site} />}
        <div className="flex min-w-0 flex-col">
          <div ref={sentinel} aria-hidden="true" className="h-px" />
          <header
            ref={bar}
            id="bar"
            tabIndex={-1}
            data-scrolled={scrolled || undefined}
            className={cn(
              '-mt-px sticky top-0 z-(--z-sticky) flex min-h-(--toolbar-h) items-center gap-6 border-b border-transparent px-(--gutter) outline-none',
              'data-scrolled:material-toolbar data-scrolled:border-border',
              // settings.md §6: the hairline shows while the SaveBar is up, even at scroll 0.
              'has-[[data-savebar]]:material-toolbar has-[[data-savebar]]:border-border',
              !showLedger && 'max-md:px-4',
            )}
          >
            {!showLedger && (
              // The switcher is a ghost: pulled 8 px out so its text starts on the content edge.
              <div className="-ml-2 flex min-w-0 items-center gap-2">
                <SiteSwitcher sites={list} current={site} />
                {tablet && (
                  <Button variant="ghost" onClick={toggleLedger} aria-keyshortcuts="Control+\">
                    {t('Reports')}
                  </Button>
                )}
              </div>
            )}
            {/* The leading slot: page scope controls (reports) or the SaveBar (settings). */}
            {tablet && (
              <div id="bar-lead" ref={setScopeSlot} className="flex min-w-0 items-center" />
            )}
            {/* biome-ignore lint/a11y/useSemanticElements: a labelled toolbar group, not a fieldset. */}
            <div
              role="group"
              aria-label={t('Your tools')}
              className="ml-auto flex shrink-0 items-center gap-2"
            >
              {tablet && (
                <Button
                  variant="ghost"
                  onClick={() => setPalette(true)}
                  aria-label={barWidth < 704 ? t('Search') : undefined}
                  aria-keyshortcuts={isMac ? 'Meta+K' : 'Control+K'}
                  title={
                    barWidth < 704 ? (isMac ? t('Search (⌘K)') : t('Search (Ctrl+K)')) : undefined
                  }
                >
                  {barWidth < 704 ? (
                    <Search aria-hidden="true" />
                  ) : (
                    <>
                      {t('Search')}
                      <kbd className="font-sans text-caption text-fg-subtle pointer-coarse:hidden">
                        {isMac ? '⌘K' : t('Ctrl K')}
                      </kbd>
                    </>
                  )}
                </Button>
              )}
              {/* Phones without a website or app have no tab bar: Search sits in the top bar. */}
              {!tablet && !sid && (
                <IconButton label={t('Search')} onClick={() => setPalette(true)}>
                  <Search aria-hidden="true" />
                </IconButton>
              )}
              {tablet && <span aria-hidden="true" className="mx-1 h-5 w-px bg-border-strong" />}
              <AccountMenu onShortcuts={() => setShortcuts(true)} />
            </div>
          </header>
          <main
            id="main"
            tabIndex={-1}
            className={cn(
              'flex-1 pb-8 outline-none',
              sid && 'max-md:pb-[calc(4.5rem+env(safe-area-inset-bottom))]',
              showLedger ? 'px-(--gutter)' : 'px-4 sm:px-6',
            )}
          >
            {children}
          </main>
        </div>
      </div>

      {/* A bar with Search alone is no tab bar (onboarding): only with a website or app. */}
      {!tablet && sid && <TabBar siteId={sid} onSearch={() => setPalette(true)} />}

      <AppPalette
        open={palette}
        onOpenChange={setPalette}
        sites={list}
        site={site}
        onShortcuts={() => setShortcuts(true)}
        onToggleLedger={toggleLedger}
        ledgerHidden={ledgerHidden}
      />
      <ShortcutsDialog open={shortcuts} onOpenChange={setShortcuts} />
    </ShellCtx.Provider>
  )
}

/**
 * The current tab of the phone tab bar: Overview and Realtime by route; every other page (areas,
 * goals, funnels, dashboards, settings, All sites) is reached from the Reports page, so Reports
 * marks "you are here" (accept-usability M3).
 */
export function currentTab(pathname: string): 'overview' | 'realtime' | 'reports' {
  if (/^\/sites\/\d+\/?$/.test(pathname)) return 'overview'
  if (/^\/sites\/\d+\/realtime\/?$/.test(pathname)) return 'realtime'
  return 'reports'
}

/** < 768 px tab bar (§3.10): Overview · Reports · Realtime · Search. */
function TabBar({ siteId, onSearch }: { siteId: string; onSearch: () => void }) {
  const pathname = useRouterState({ select: (s) => s.location.pathname })
  const tab = currentTab(pathname)
  const isReports = tab === 'reports'
  const isRealtime = tab === 'realtime'
  const isOverview = tab === 'overview'
  const item = (current: boolean) =>
    cn(
      'flex min-h-[3.0625rem] flex-1 flex-col items-center justify-center gap-0.5 text-caption',
      current ? 'font-semibold text-fg' : 'text-fg-muted',
    )
  return (
    <nav
      data-tabbar
      aria-label={t('Tabs')}
      className="material fixed inset-x-0 bottom-0 z-(--z-bars) flex border-t pb-[env(safe-area-inset-bottom)]"
    >
      <Link
        to="/sites/$siteId"
        activeOptions={{ exact: true }}
        params={{ siteId }}
        aria-current={isOverview ? 'page' : undefined}
        className={item(isOverview)}
      >
        <LayoutDashboard aria-hidden="true" className="size-6" strokeWidth={1.75} />
        {t('Overview')}
      </Link>
      <Link
        to="/sites/$siteId/reports"
        params={{ siteId }}
        aria-current={isReports ? 'page' : undefined}
        className={item(isReports)}
      >
        <LayoutList aria-hidden="true" className="size-6" strokeWidth={1.75} />
        {t('Reports')}
      </Link>
      <Link
        to="/sites/$siteId/realtime"
        params={{ siteId }}
        aria-current={isRealtime ? 'page' : undefined}
        className={item(isRealtime)}
      >
        <Activity aria-hidden="true" className="size-6" strokeWidth={1.75} />
        {t('Realtime')}
      </Link>
      <button type="button" onClick={onSearch} className={item(false)}>
        <Search aria-hidden="true" className="size-6" strokeWidth={1.75} />
        {t('Search')}
      </button>
    </nav>
  )
}
