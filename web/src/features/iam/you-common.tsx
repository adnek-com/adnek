import { useNavigate, useSearch } from '@tanstack/react-router'
import { AlertTriangle } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Fact } from '@/components/settings/page'
import { Badge } from '@/components/ui/badge'
import type { SortState } from '@/components/ui/data-table'
import { Skeleton } from '@/components/ui/skeleton'
import { useSites } from '@/lib/api/client'
import { formatDate } from '@/lib/format'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { type Me, type MeUser, useMe } from './api'
import { scopeText } from './consent'

/* settings.md §7 "You": Profile (T2), Sign-in & security (T4), API tokens and Connected apps (T3).
   Every dialog whose action may need step-up wraps its body in <ReauthGate> (§5.4: reauth is a
   step inside the current dialog). */

// ── Shared ───────────────────────────────────────────────────────────────────────────────────

/** You panes need a browser sign-in: tokens cannot change accounts. */
export function useSessionUser(): { me?: Me; ok: boolean; pending: boolean } {
  const me = useMe()
  return {
    me: me.data,
    ok: me.data?.credential_type === 'session' && !!me.data.user,
    pending: me.isPending,
  }
}

export const SIGN_IN = t('a browser sign-in')
const DAY = 86_400_000

/** §8 loading: rows as skeleton bars at their final height. */
export function SkeletonRows({ rows = 3 }: { rows?: number }) {
  return (
    <div aria-busy="true">
      {['a', 'b', 'c', 'd'].slice(0, rows).map((k) => (
        <div
          key={k}
          className="flex h-(--set-row) items-center border-t px-(--card-p) first:border-t-0"
        >
          <Skeleton className="h-4 w-full" />
        </div>
      ))}
    </div>
  )
}

/** Starts a ⌘K action (`?action=…`) once the pane is ready, then drops it from the URL. */
export function usePaneAction(ready: boolean, run: (action: string) => void) {
  const { action } = useSearch({ strict: false }) as { action?: string }
  const navigate = useNavigate()
  const runRef = useRef(run)
  runRef.current = run
  useEffect(() => {
    if (!ready || !action) return
    runRef.current(action)
    void navigate({
      to: '.',
      search: ((s: Record<string, unknown>) => ({ ...s, action: undefined })) as never,
      replace: true,
    })
  }, [ready, action, navigate])
}

/** Primary cells carry `data-row={id}`: the row element to focus (table row, or the list row's ⋯). */
function rowEl(root: HTMLElement | null, id: string): HTMLElement | null {
  const row = root?.querySelector(`[data-row="${id}"]`)?.closest<HTMLElement>('tr, li')
  if (!row) return null
  return row.matches('tr') ? row : row.querySelector<HTMLElement>('button')
}

/**
 * §5.2 focus around a row's alert: after delete the next row (else the previous one, else the
 * empty state's action); after cancel the row itself. After create: `el(id)`.
 */
export function useRowFocus() {
  const root = useRef<HTMLDivElement>(null)
  const plan = useRef<{ row: string; next?: string; gone: boolean }>(undefined)
  return {
    root,
    el: (id: number | string) => rowEl(root.current, String(id)),
    /** The alert for this row opens. */
    mark(id: number | string) {
      const ids = [...(root.current?.querySelectorAll<HTMLElement>('[data-row]') ?? [])].map(
        (e) => e.dataset.row,
      )
      const i = ids.indexOf(String(id))
      plan.current = { row: String(id), next: ids[i + 1] ?? ids[i - 1], gone: false }
    },
    /** The row was deleted. */
    gone() {
      if (plan.current) plan.current.gone = true
    },
    restore(e: Event) {
      const p = plan.current
      plan.current = undefined
      if (!p) return
      const el = !p.gone
        ? rowEl(root.current, p.row)
        : p.next
          ? rowEl(root.current, p.next)
          : root.current?.querySelector<HTMLElement>('button')
      if (!el) return
      e.preventDefault()
      el.focus()
    },
  }
}

export function useSort(id: string, desc = false) {
  const [sort, onSortChange] = useState<SortState>({ id, desc })
  return { sort, onSortChange }
}

/** Text columns after the primary one: left-aligned, plain ink (DataTable's metric cell, restyled). */
export const textCol = (w: string) => cn(w, 'text-left font-normal text-fg')

const METHOD: Record<string, string> = {
  password: t('Password'),
  passkey: t('Passkey'),
  totp: t('Password + app code'),
  recovery_code: t('Recovery code'),
}
export const methodLabel = (m: string) => METHOD[m] ?? m
export const twoStepOn = (u: MeUser) => u.totp || u.passkeys

export function TwoStep({ on }: { on: boolean }) {
  return (
    <Fact parts={[on ? { text: t('On'), tone: 'good' } : { text: t('Off'), tone: 'attention' }]} />
  )
}

// ── Tables shared by API tokens and Connected apps ───────────────────────────────────────────

/** Mono scope chips, max 2 + "+n"; the full list as a tooltip. */
export function ScopeChips({ scopes }: { scopes: string[] }) {
  return (
    <span
      className="flex min-w-0 items-center gap-1 overflow-hidden"
      title={scopes.map((s) => scopeText(s).label).join(', ')}
    >
      {scopes.slice(0, 2).map((s) => (
        <code
          key={s}
          className="shrink-0 rounded-sm border px-1.5 font-mono text-caption text-fg-muted"
        >
          {s}
        </code>
      ))}
      {scopes.length > 2 && (
        <span className="shrink-0 text-caption text-fg-muted">+{scopes.length - 2}</span>
      )}
    </span>
  )
}

/** "⚠ 6 days" within 14 days, "Never", the "Expired" badge, else the date. */
export function Expiry({ iso }: { iso: string | null }) {
  if (!iso) return <span className="text-fg-muted">{t('Never')}</span>
  const days = Math.ceil((Date.parse(iso) - Date.now()) / DAY)
  const abs = formatDate(iso)
  if (days <= 0)
    return (
      <Badge variant="danger" title={abs}>
        {t('Expired')}
      </Badge>
    )
  if (days <= 14)
    return (
      <span title={abs} className="text-warning-subtle-fg">
        <AlertTriangle aria-hidden="true" className="mr-1 inline size-3.5 align-[-2px]" />
        <span className="sr-only">{t('Expires in')} </span>
        {t('{count} days', { count: days })}
      </span>
    )
  return <time dateTime={iso}>{abs}</time>
}

export function useSiteText() {
  const sites = useSites()
  return (ids: number[] | null, all = t('All websites and apps')) => {
    if (!ids?.length) return all
    const names = ids.map(
      (id) => sites.data?.find((s) => s.id === id)?.name ?? t('Website {id}', { id }),
    )
    return names.length === 1
      ? (names[0] ?? all)
      : t('{count} websites and apps', { count: names.length })
  }
}
