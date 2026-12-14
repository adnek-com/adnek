import type { ComponentType } from 'react'
import { ApprovalsPane } from '@/features/approvals/approvals'
import { AiAccessPane } from './ai-access'
import { AuditPane, InstanceAuditPane } from './audit'
import { OrgGeneralPane } from './org-general-pane'
import { MembersPane, PoliciesPane, ServiceAccountsPane } from './org-panes'
import { OrgTokensPane } from './org-tokens'
import { SSOPane } from './sso'
import { AppsPane, ProfilePane, SecurityPane, TokensPane } from './you-panes'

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
