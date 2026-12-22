import { useRouterState } from '@tanstack/react-router'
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
