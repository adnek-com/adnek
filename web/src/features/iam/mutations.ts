import { type QueryKey, useMutation, useQueryClient } from '@tanstack/react-query'
import { invalidateSite, keys } from '@/lib/api/keys'
import * as iam from './api'

// Every IAM write of a signed-in user as a useMutation hook: which caches a write makes stale is
// decided here, not in components. (Separate from api.ts so tests can replace its calls.)

interface Opts<R> {
  /** Runs after the write and before the refetch (focus moves while the row is still there). */
  done?: (result: R) => void
  /** false: resolve at once and refetch in the background. */
  wait?: boolean
}

/** A write as a mutation that refreshes `stale`; the returned function is its mutateAsync. */
function useWrite<A extends unknown[], R>(
  write: (...args: A) => Promise<R>,
  stale?: (...args: A) => QueryKey[],
  { done, wait = true }: Opts<R> = {},
) {
  const qc = useQueryClient()
  const { mutateAsync } = useMutation({
    mutationFn: (args: A) => write(...args),
    // Offline fails with the error right away instead of pausing until the network is back.
    networkMode: 'always',
    // Arguments and results hold passwords and show-once secrets: keep none around.
    gcTime: 0,
    onSuccess: async (result, args) => {
      done?.(result)
      for (const queryKey of stale?.(...args) ?? []) {
        const refetch = qc.invalidateQueries({ queryKey })
        if (wait) await refetch
      }
    },
  })
  return (...args: A) => mutateAsync(args)
}

// ── Me ───────────────────────────────────────────────────────────────────────────────────────

export function useUpdateProfile() {
  const qc = useQueryClient()
  return useWrite(iam.updateProfile, undefined, {
    done: (me) => qc.setQueryData(keys.me(), me),
  })
}
export const useRequestEmailVerification = () => useWrite(iam.requestEmailVerification)
export const useChangePassword = () => useWrite(iam.changePassword)

export const useBeginTotp = () => useWrite(iam.beginTotp)
export const useConfirmTotp = () => useWrite(iam.confirmTotp, () => [keys.me()], { wait: false })
export const useDisableTotp = () => useWrite(iam.disableTotp, () => [keys.me()])
export const useRegenerateRecoveryCodes = () =>
  useWrite(iam.regenerateRecoveryCodes, () => [keys.me()], { wait: false })

export const useCreatePasskeyCredential = () => useWrite(iam.createPasskeyCredential)
export const useSavePasskey = () => useWrite(iam.savePasskey, () => [keys.me()])
export const useRenamePasskey = () => useWrite(iam.renamePasskey, () => [keys.me('passkeys')])
export const useDeletePasskey = (done: () => void) =>
  useWrite(iam.deletePasskey, () => [keys.me()], { done })

export const useRevokeSession = (done: () => void) =>
  useWrite(iam.revokeSession, () => [keys.me('sessions')], { done })
export const useRevokeOtherSessions = () =>
  useWrite(iam.revokeOtherSessions, () => [keys.me('sessions')])

// Your own tokens and connections are also rows of the org lists, and the other way round.
export const useCreateMyToken = () =>
  useWrite(iam.createMyToken, (org) => [keys.me('tokens'), keys.org(org, 'tokens')])
export const useRevokeMyToken = (done: () => void) =>
  useWrite(iam.revokeMyToken, () => [keys.me('tokens'), keys.org()], { done })
export const useRevokeMyOAuthGrant = (done: () => void) =>
  useWrite(iam.revokeMyOAuthGrant, () => [keys.me('oauth-grants'), keys.org()], { done })
export const useSetMyOAuthGrantRestrictions = () =>
  useWrite(iam.setMyOAuthGrantRestrictions, () => [keys.me('oauth-grants'), keys.org()], {
    wait: false,
  })

/** Step-up confirmation: `confirm` is one of the reauthWith… calls. */
export function useReauth() {
  const qc = useQueryClient()
  const run = useWrite((confirm: () => Promise<unknown>) => confirm())
  return async (confirm: () => Promise<unknown>) => {
    await run(confirm)
    await qc.invalidateQueries({ queryKey: keys.me(), exact: true })
  }
}

export const useDecideConsent = () => useWrite(iam.decideConsent)

// ── Members and invitations ──────────────────────────────────────────────────────────────────

/** Optimistic: the role shows at once and goes back if the API refuses. */
export function useSetMemberRole() {
  const qc = useQueryClient()
  const patch = (org: number, user: number, role: string) =>
    qc.setQueryData<{ members: iam.Member[] }>(
      keys.org(org, 'members'),
      (d) =>
        d && { ...d, members: d.members.map((m) => (m.user_id === user ? { ...m, role } : m)) },
    )
  const { mutateAsync } = useMutation({
    mutationFn: (v: { org: number; user: number; role: iam.OrgRole; prev: string }) =>
      iam.updateMember(v.org, v.user, { role: v.role }),
    networkMode: 'always',
    onMutate: (v) => void patch(v.org, v.user, v.role),
    onError: (_, v) => void patch(v.org, v.user, v.prev),
    onSuccess: (_, v) => void qc.invalidateQueries({ queryKey: keys.org(v.org, 'members') }),
  })
  return mutateAsync
}

export const useSetMemberDisabled = () =>
  useWrite(
    (org: number, user: number, disabled: boolean) => iam.updateMember(org, user, { disabled }),
    (org) => [keys.org(org, 'members')],
    { wait: false },
  )

export interface SiteAccessChange {
  /** Set when the org-wide visitor data flag changed. */
  visitorData?: boolean
  removed: number[]
  set: iam.SiteGrant[]
}

export const useSaveSiteAccess = () =>
  useWrite(
    async (org: number, user: number, change: SiteAccessChange) => {
      if (change.visitorData !== undefined)
        await iam.updateMember(org, user, { visitor_data: change.visitorData })
      for (const site of change.removed) await iam.removeSiteGrant(org, user, site)
      for (const g of change.set)
        await iam.setSiteGrant(org, user, g.site_id, g.role, !!g.visitor_data)
    },
    (org) => [keys.org(org, 'members')],
  )

/** Hands the member's agents to `successor` first; `self` is leaving, which also changes /me. */
export const useRemoveMember = (
  self: boolean,
  done: (result: Awaited<ReturnType<typeof iam.removeMember>>) => void,
) =>
  useWrite(
    async (org: number, user: number, agents: number[], successor?: number, heir?: number) => {
      if (successor !== undefined)
        for (const id of agents)
          await iam.updateServiceAccount(org, id, { supervisor_user_id: successor })
      return iam.removeMember(org, user, heir)
    },
    (org) => (self ? [keys.org(org), keys.me()] : [keys.org(org)]),
    { done },
  )

/** One invitation per address; a failed one reports its error and the others still go out. */
export function useCreateInvitations() {
  const qc = useQueryClient()
  const { mutateAsync } = useMutation({
    mutationFn: async ({ org, invites }: { org: number; invites: iam.InviteBody[] }) => {
      const out: { email: string; id?: number; url?: string; error?: string }[] = []
      for (const body of invites) {
        try {
          const res = await iam.createInvitation(org, body)
          out.push({ email: body.email, id: res.invitation.id, url: res.invite_url })
        } catch (err) {
          out.push({ email: body.email, error: iam.errorText(err) })
        }
      }
      return out
    },
    networkMode: 'always',
    gcTime: 0,
    onSuccess: (_, v) => qc.invalidateQueries({ queryKey: keys.org(v.org, 'invitations') }),
  })
  return mutateAsync
}

export const useResendInvitation = () =>
  useWrite(iam.resendInvitation, (org) => [keys.org(org, 'invitations')])
export const useRevokeInvitation = (done: () => void) =>
  useWrite(iam.revokeInvitation, (org) => [keys.org(org, 'invitations')], { done })

// ── Service accounts, agents and tokens ──────────────────────────────────────────────────────

export const useCreateServiceAccount = () =>
  useWrite(iam.createServiceAccount, (org) => [keys.org(org, 'service-accounts')])
export const useSetServiceAccountDisabled = () =>
  useWrite(
    (org: number, id: number, disabled: boolean) => iam.updateServiceAccount(org, id, { disabled }),
    (org) => [keys.org(org, 'service-accounts')],
  )
export const useUpdateAgent = () =>
  useWrite(iam.updateServiceAccount, (org) => [keys.org(org)], { wait: false })
export const useDeleteServiceAccount = (done: () => void) =>
  useWrite(iam.deleteServiceAccount, (org) => [keys.org(org, 'service-accounts')], { done })

export const useCreateServiceToken = (done: (created: iam.CreatedToken) => void) =>
  useWrite(iam.createServiceToken, (org) => [keys.org(org)], { done })
export const useRevokeServiceToken = () =>
  useWrite(iam.revokeServiceToken, (org) => [keys.org(org)])
export const useRevokeAgentTokens = () =>
  useWrite(
    async (org: number, id: number, tokens: number[]) => {
      for (const token of tokens) await iam.revokeServiceToken(org, id, token)
    },
    (org) => [keys.org(org)],
  )
export const useRotateServiceAccountClient = () =>
  useWrite(iam.rotateServiceAccountClient, (org) => [keys.org(org)], { wait: false })
export const useSetServiceTokenRestrictions = () =>
  useWrite(iam.setServiceTokenRestrictions, (org) => [keys.org(org)], { wait: false })
export const useSetWriteWithoutConfirmation = () =>
  useWrite(iam.setWriteWithoutConfirmation, (org) => [keys.org(org)])

export const useRevokeOrgToken = (done: () => void) =>
  useWrite(iam.revokeOrgToken, (org) => [keys.org(org, 'tokens'), keys.me('tokens')], { done })
export const useRevokeOrgOAuthGrant = () =>
  useWrite(iam.revokeOrgOAuthGrant, (org) => [keys.org(org), keys.me('oauth-grants')])
export const useRevokeAllAIAccess = () =>
  useWrite(iam.revokeAllAIAccess, (org) => [keys.org(org), keys.me('oauth-grants')])

export const useCreateEmbedProfile = () =>
  useWrite(iam.createEmbedProfile, (org) => [keys.org(org)], { wait: false })
export const useUpdateEmbedProfile = (opts?: { wait: boolean }) =>
  useWrite(iam.updateEmbedProfile, (org) => [keys.org(org)], opts)

// ── Organization ─────────────────────────────────────────────────────────────────────────────

/** Saves run on the latest stored policy, so queued saves lose no fields. */
export function useSavePolicy(org: number, saved: iam.Policy) {
  const qc = useQueryClient()
  const key = keys.org(org, 'policies')
  return useWrite(
    (fields: Partial<iam.Policy>) =>
      iam.updatePolicy(org, { ...(qc.getQueryData<iam.Policy>(key) ?? saved), ...fields }),
    undefined,
    { done: (next) => qc.setQueryData(key, next) },
  )
}

export function useCreateOrg(done: (org: { id: number; name: string }) => void) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: iam.createOrg,
    onSuccess: async (o) => {
      await qc.invalidateQueries({ queryKey: keys.me() })
      done(o)
    },
  })
}

export function useRenameOrg(org: number, done: (org: { name: string }) => void) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (name: string) => iam.renameOrg(org, name),
    onSuccess: (o) => {
      void qc.invalidateQueries({ queryKey: keys.me() })
      done(o)
    },
  })
}

export function useDeleteOrg(org: number, done: () => void) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (confirmName: string) => iam.deleteOrg(org, confirmName),
    onSuccess: () => {
      done()
      void qc.invalidateQueries({ queryKey: keys.me() })
      void qc.invalidateQueries({ queryKey: keys.sites() })
    },
  })
}

export function useRestoreSite(
  org: number,
  on: { done: (site: { name: string }) => void; failed: (e: Error) => void },
) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (s: { id: number; name: string }) => iam.restoreSite(org, s.id),
    onSuccess: (_, s) => {
      on.done(s)
      void qc.invalidateQueries({ queryKey: keys.org(org, 'trash') })
      invalidateSite(qc)
    },
    onError: on.failed,
  })
}

export function usePurgeSite(org: number, site: number, done: () => void) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (confirmName: string) => iam.purgeSite(site, confirmName),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: keys.org(org, 'trash') })
      done()
    },
  })
}

// ── Single sign-on ───────────────────────────────────────────────────────────────────────────

export function useSaveSSO() {
  const qc = useQueryClient()
  const { mutateAsync } = useMutation({
    mutationFn: ({ org, body }: { org: number; body: iam.SSOInput }) => iam.saveSSO(org, body),
    networkMode: 'always',
    // The body holds the client secret.
    gcTime: 0,
    onSuccess: (next, v) => void qc.setQueryData(keys.org(v.org, 'sso'), next),
  })
  return mutateAsync
}
export const useTestSSO = () => useWrite(iam.testSSO)
export const useRemoveSSO = () => useWrite(iam.removeSSO, (org) => [keys.org(org, 'sso')])
export const useDomainAction = () => useWrite(iam.domainAction, (org) => [keys.org(org, 'sso')])
