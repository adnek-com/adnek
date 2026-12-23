import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { renderHook } from '@testing-library/react'
import { createElement, type ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import * as api from './api'
import * as m from './mutations'

vi.mock('./api')

function setup<H>(hook: () => H) {
  const qc = new QueryClient()
  const spy = vi.spyOn(qc, 'invalidateQueries')
  const { result } = renderHook(hook, {
    wrapper: ({ children }: { children: ReactNode }) =>
      createElement(QueryClientProvider, { client: qc }, children),
  })
  return { qc, run: result.current, stale: () => spy.mock.calls.map((c) => c[0]?.queryKey) }
}

// The component tests mock './api', so only this sees which caches a write refreshes.
type Run = (...args: unknown[]) => Promise<unknown>
const cases: [string, () => unknown, unknown[], unknown[][]][] = [
  ['member disabled', m.useSetMemberDisabled, [7, 2, true], [['org', 7, 'members']]],
  ['invitation resend', m.useResendInvitation, [7, 3], [['org', 7, 'invitations']]],
  [
    'invitation create',
    m.useCreateInvitations,
    [{ org: 7, invites: [] }],
    [['org', 7, 'invitations']],
  ],
  ['service account create', m.useCreateServiceAccount, [7, {}], [['org', 7, 'service-accounts']]],
  [
    'service account disable',
    m.useSetServiceAccountDisabled,
    [7, 4, true],
    [['org', 7, 'service-accounts']],
  ],
  ['agent token create', () => m.useCreateServiceToken(() => {}), [7, 4, {}], [['org', 7]]],
  ['SSO remove', m.useRemoveSSO, [7], [['org', 7, 'sso']]],
  ['session revoke', () => m.useRevokeSession(() => {}), [5], [['me', 'sessions']]],
  [
    'my token create',
    m.useCreateMyToken,
    [7, {}],
    [
      ['me', 'tokens'],
      ['org', 7, 'tokens'],
    ],
  ],
  ['my token revoke', () => m.useRevokeMyToken(() => {}), [5], [['me', 'tokens'], ['org']]],
  [
    'my app disconnect',
    () => m.useRevokeMyOAuthGrant(() => {}),
    [5],
    [['me', 'oauth-grants'], ['org']],
  ],
  [
    'my app restrictions',
    m.useSetMyOAuthGrantRestrictions,
    [5, {}],
    [['me', 'oauth-grants'], ['org']],
  ],
  [
    'org token revoke',
    () => m.useRevokeOrgToken(() => {}),
    [7, 5],
    [
      ['org', 7, 'tokens'],
      ['me', 'tokens'],
    ],
  ],
  [
    'org app disconnect',
    m.useRevokeOrgOAuthGrant,
    [7, 5],
    [
      ['org', 7],
      ['me', 'oauth-grants'],
    ],
  ],
  [
    'revoke all AI access',
    m.useRevokeAllAIAccess,
    [7],
    [
      ['org', 7],
      ['me', 'oauth-grants'],
    ],
  ],
]

describe('iam mutations', () => {
  beforeEach(() => vi.resetAllMocks())

  it.each(cases)('%s refreshes its caches', async (_, hook, args, keys) => {
    const { run, stale } = setup(hook)
    await (run as Run)(...args)
    await vi.waitFor(() => expect(stale()).toEqual(keys))
  })

  it('shows a new role at once and takes it back when the API refuses', async () => {
    const { qc, run } = setup(m.useSetMemberRole)
    const role = () => qc.getQueryData<{ members: api.Member[] }>(['org', 7, 'members'])?.members[0]
    qc.setQueryData(['org', 7, 'members'], { members: [{ user_id: 2, role: 'viewer' }] })
    let shown: string | undefined
    vi.mocked(api.updateMember).mockImplementation(async () => {
      shown = role()?.role
      throw new Error('refused')
    })
    await expect(run({ org: 7, user: 2, role: 'admin', prev: 'viewer' })).rejects.toThrow('refused')
    expect(shown).toBe('admin')
    expect(role()?.role).toBe('viewer')
  })
})
