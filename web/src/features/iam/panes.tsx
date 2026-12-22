import type { ComponentType } from 'react'
import { ApprovalsPane } from '@/features/approvals/approvals'
import { AiAccessPane } from './ai-access'
import { AuditPane, InstanceAuditPane } from './audit'
import { MembersPane } from './members'
import { AppsPane } from './my-apps'
import { TokensPane } from './my-tokens'
import { OrgGeneralPane } from './org-general-pane'
import { OrgTokensPane } from './org-tokens'
import { PoliciesPane } from './policies'
import { ProfilePane } from './profile'
import { SecurityPane } from './security'
import { ServiceAccountsPane } from './service-accounts'
import { SSOPane } from './sso'

/** Settings panes of the IAM area; each owns its head row (Save changes, Invite people, …). */
export const IAM_PANES: Record<string, ComponentType> = {
  'org-general': OrgGeneralPane,
  members: MembersPane,
  'service-accounts': ServiceAccountsPane,
  policies: PoliciesPane,
  sso: SSOPane,
  'org-tokens': OrgTokensPane,
  'ai-access': AiAccessPane,
  audit: AuditPane,
  profile: ProfilePane,
  security: SecurityPane,
  tokens: TokensPane,
  apps: AppsPane,
  approvals: ApprovalsPane,
  'instance-audit': InstanceAuditPane,
}
