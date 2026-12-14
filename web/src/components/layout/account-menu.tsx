import { useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { ArrowUpRight } from 'lucide-react'
import { useState } from 'react'
import {
  Menu,
  MenuContent,
  MenuItem,
  MenuLabel,
  MenuRadioGroup,
  MenuRadioItem,
  MenuSeparator,
  MenuSub,
  MenuSubContent,
  MenuSubTrigger,
  MenuTrigger,
} from '@/components/ui/menu'
import { setCurrentOrg, useCurrentOrg, useMe } from '@/features/iam/api'
import { initials } from '@/features/iam/common'
import { CreateOrgDialog } from '@/features/iam/org-general-pane'
import { signOut as endSession } from '@/features/iam/session'
import { t } from '@/lib/i18n'

const DOCS_URL = 'https://github.com/adnek-com/adnek#readme'
const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)

/**
 * Refinement v2 (V2.3): identity and session only. Header · Settings… · Keyboard shortcuts ·
 * Help and documentation · Sign out (Switch organization… with ≥ 2 orgs, Create organization… when allowed).
 * Appearance, density, language and the version live in Settings. Non-modal (HIG amendment 3).
 */
export function AccountMenu({ onShortcuts }: { onShortcuts: () => void }) {
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const me = useMe()
  const org = useCurrentOrg()
  const orgs = me.data?.orgs ?? []
  const user = me.data?.user
  // User session: name / email + organization. Token session (V2.3): token name + org name.
  const tokenName = me.data?.token_name
  const line1 = user
    ? user.name || user.email
    : tokenName
      ? t('API token “{tokenName}”', { tokenName })
      : t('Signed in with an API token')
  const line2 = user
    ? [user.name ? user.email : '', org?.name].filter(Boolean).join(' · ')
    : (me.data?.org?.name ?? (me.data ? `Organization ${me.data.org_id}` : ' '))
  const avatar = user ? initials(user.name, user.email) : 'API'
  const [creating, setCreating] = useState(false)

  async function signOut() {
    await endSession()
    navigate({ to: '/login' })
  }

  return (
    <>
      <Menu modal={false}>
        <MenuTrigger className="flex size-(--control-h) min-h-(--control-h) shrink-0 items-center justify-center rounded-full bg-selected text-caption font-semibold tracking-[.02em] text-fg ring-1 ring-border-strong ring-inset hover:bg-fg hover:text-background hover:ring-0 data-[state=open]:bg-fg data-[state=open]:text-background data-[state=open]:ring-0">
          {/* Name from content, not aria-label: the visible initials are not part of it (WCAG 2.5.3). */}
          <span aria-hidden="true">{avatar}</span>
          <span className="sr-only">
            {t('Account: {line1}{value}', { line1, value: org?.name ? `, ${org.name}` : '' })}
          </span>
        </MenuTrigger>
        <MenuContent align="end" className="material w-70">
          <MenuLabel className="flex items-center gap-2.5 py-2 font-normal">
            <span
              aria-hidden="true"
              className="flex size-8 shrink-0 items-center justify-center rounded-full bg-selected text-caption font-semibold text-fg ring-1 ring-border-strong ring-inset"
            >
              {avatar}
            </span>
            <span className="flex min-w-0 flex-col">
              <span className="truncate text-body font-medium text-fg">{line1}</span>
              <span className="truncate text-caption text-fg-muted">{line2}</span>
            </span>
          </MenuLabel>
          {orgs.length > 1 && (
            <MenuSub>
              <MenuSubTrigger>{t('Switch organization…')}</MenuSubTrigger>
              <MenuSubContent className="material w-64">
                <MenuRadioGroup
                  value={String(org?.id)}
                  onValueChange={(v) => {
                    setCurrentOrg(Number(v))
                    void queryClient.invalidateQueries({ queryKey: ['org'] })
                  }}
                >
                  {orgs.map((o) => (
                    <MenuRadioItem key={o.id} value={String(o.id)}>
                      <span className="truncate">{o.name}</span>
                    </MenuRadioItem>
                  ))}
                </MenuRadioGroup>
              </MenuSubContent>
            </MenuSub>
          )}
          {user?.can_create_orgs && (
            <MenuItem onSelect={() => setCreating(true)}>{t('Create organization…')}</MenuItem>
          )}
          <MenuSeparator />
          <MenuItem onSelect={() => navigate({ to: '/settings' })}>
            <span className="flex-1">{t('Settings…')}</span>
            <kbd className="font-sans text-caption text-fg-subtle pointer-coarse:hidden">
              {isMac ? '⌘,' : t('Ctrl ,')}
            </kbd>
          </MenuItem>
          <MenuItem onSelect={onShortcuts}>
            <span className="flex-1">{t('Keyboard shortcuts')}</span>
            <kbd className="font-sans text-caption text-fg-subtle">?</kbd>
          </MenuItem>
          <MenuItem onSelect={() => window.open(DOCS_URL, '_blank', 'noopener,noreferrer')}>
            <span className="flex-1">{t('Help and documentation')}</span>
            <ArrowUpRight aria-hidden="true" className="size-3.5 text-fg-subtle" />
          </MenuItem>
          <MenuSeparator />
          <MenuItem onSelect={() => void signOut()}>{t('Sign out')}</MenuItem>
        </MenuContent>
      </Menu>
      {creating && <CreateOrgDialog onClose={() => setCreating(false)} />}
    </>
  )
}
