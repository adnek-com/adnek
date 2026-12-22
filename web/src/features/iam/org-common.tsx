import { useRouterState } from '@tanstack/react-router'
import { AlertTriangle, Check } from 'lucide-react'
import { useRef } from 'react'
import { FormPage, NoAccess } from '@/components/settings/page'
import { t } from '@/lib/i18n'
import { useCurrentOrg, useMe } from './api'

// settings.md §7 Organization: Members (T3, invitations as rows), Service accounts (T3 + inspector
// sheet), Security policies (T2 form groups + SaveBar).

/** Roles whose org-level visitor data add-on can be switched (§3.1). */
export const VISITOR_DATA_ROLES = ['analyst', 'viewer']
export const SITE_ROLE_LABEL: Record<string, string> = {
  site_admin: t('Admin'),
  analyst: t('Analyst'),
  viewer: t('Viewer'),
}
export const DAY = 86_400_000

export const article = (word: string) => (/^[aeiou]/i.test(word) ? 'an' : 'a')

export function useOrg() {
  const org = useCurrentOrg()
  const me = useMe().data
  return {
    org,
    perms: org?.permissions ?? [],
    me,
    session: me?.credential_type === 'session',
  }
}

/** Focuses a row by id once it is rendered (after create: the new row; after delete: the next). */
function focusRow(id: string, tries = 30) {
  const el = document.querySelector<HTMLElement>(`[data-row-id="${id}"]`)
  const target = el?.tagName === 'LI' ? el.querySelector<HTMLElement>('button, [tabindex]') : el
  if (target) target.focus()
  else if (tries > 0) requestAnimationFrame(() => focusRow(id, tries - 1))
}

/**
 * Focus return for dialogs opened from a row menu (the menu trigger is gone by then): the row in
 * `ref`, else Radix's default.
 */
export function useReturnFocus() {
  const ref = useRef<string>(undefined)
  const restore = (e: Event) => {
    const id = ref.current
    if (!id) return
    e.preventDefault()
    focusRow(id)
  }
  return { ref, restore }
}

/** The displayed row after `id` (or before it when it was last): focus after a delete. */
export const neighbour = (id: string) => {
  const row = document.querySelector(`[data-row-id="${id}"]`)
  return (
    (row?.nextElementSibling ?? row?.previousElementSibling)?.getAttribute('data-row-id') ??
    undefined
  )
}

/** ?status= and ?action= of the settings route (settings.md §2.2, ⌘K actions). */
export function useSettingsSearch() {
  return useRouterState({
    select: (s) => s.location.search as { status?: string; action?: string },
  })
}

export function NoOrgAccess({ pane, session }: { pane: string; session: boolean }) {
  return (
    <FormPage title={pane}>
      <NoAccess
        pane={pane}
        reason={session ? t('the admin or owner role') : t('a browser sign-in')}
        signIn={!session}
      >
        {pane === 'Members' ? t('Members are visible to admins and owners.') : undefined}
      </NoAccess>
    </FormPage>
  )
}

/** Commit-per-control text ("✓ On" / "⚠ Off"): never colour alone. */
export function TwoStep({ on }: { on: boolean }) {
  return on ? (
    <span className="inline-flex items-center gap-1 text-success">
      <Check aria-hidden="true" className="size-3.5" />
      {t('On')}
    </span>
  ) : (
    <span className="inline-flex items-center gap-1 text-warning-subtle-fg">
      <AlertTriangle aria-hidden="true" className="size-3.5" />
      {t('Off')}
    </span>
  )
}
