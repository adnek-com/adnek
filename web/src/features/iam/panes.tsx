import type { ComponentType } from 'react'
import { lazyNamed } from '@/lib/lazy-named'

const orgTokens = () => import('./org-tokens')
const audit = () => import('./audit')

/** Settings panes of the IAM area; each owns its head row (Save changes, Invite people, …). */
export const IAM_PANES: Record<string, ComponentType> = {
  'org-general': lazyNamed(() => import('./org-general-pane'), 'OrgGeneralPane'),
  members: lazyNamed(() => import('./members'), 'MembersPane'),
  'service-accounts': lazyNamed(() => import('./service-accounts'), 'ServiceAccountsPane'),
  policies: lazyNamed(() => import('./policies'), 'PoliciesPane'),
  sso: lazyNamed(() => import('./sso'), 'SSOPane'),
  'org-tokens': lazyNamed(orgTokens, 'OrgTokensPane'),
  'ai-access': lazyNamed(() => import('./ai-access'), 'AiAccessPane'),
  audit: lazyNamed(audit, 'AuditPane'),
  profile: lazyNamed(() => import('./profile'), 'ProfilePane'),
  security: lazyNamed(() => import('./security'), 'SecurityPane'),
  tokens: lazyNamed(() => import('./my-tokens'), 'TokensPane'),
  apps: lazyNamed(() => import('./my-apps'), 'AppsPane'),
  approvals: lazyNamed(() => import('@/features/approvals/approvals'), 'ApprovalsPane'),
  'instance-audit': lazyNamed(audit, 'InstanceAuditPane'),
}
