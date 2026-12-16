import { beforeEach, describe, expect, it } from 'vitest'
import {
  lastPane,
  PANE_REDIRECTS,
  paneBlock,
  paneById,
  rememberPane,
  rowLabel,
  SECTION_LABELS,
  sectionPanes,
  settingsGroups,
  visiblePanes,
} from './panes'

describe('settings panes', () => {
  beforeEach(() => localStorage.clear())

  it('redirects the old pane URLs (settings.md §2.2)', () => {
    expect(PANE_REDIRECTS.invitations).toEqual({
      pane: 'members',
      search: { status: 'invited' },
    })
    expect(PANE_REDIRECTS.appearance).toEqual({ pane: 'preferences', hash: 'appearance' })
    expect(PANE_REDIRECTS.language).toEqual({ pane: 'preferences', hash: 'language' })
    expect(PANE_REDIRECTS.keyboard).toEqual({ pane: 'preferences', hash: 'keyboard' })
    expect(PANE_REDIRECTS['site-groups']).toEqual({ pane: 'org-privacy' })
    for (const id of Object.keys(PANE_REDIRECTS)) expect(paneById(id)).toBeUndefined()
  })

  it('⌘, reopens the last pane; old stored ids map to their new pane', () => {
    expect(lastPane()).toBe('overview')
    rememberPane('appearance')
    expect(lastPane()).toBe('preferences')
    rememberPane('invitations')
    expect(lastPane()).toBe('members')
    rememberPane('goals')
    expect(lastPane()).toBe('goals')
    rememberPane('nonsense')
    expect(lastPane()).toBe('overview')
  })

  it('keeps unusable panes listed and says why (D3)', () => {
    const viewer = { perms: ['org:read'], session: false, orgName: 'Acme' }
    const members = paneById('members')
    const tokens = paneById('tokens')
    if (!members || !tokens) throw new Error('missing panes')
    expect(paneBlock(members, viewer)).toBe('perm')
    expect(paneBlock(tokens, viewer)).toBe('session')
    expect(paneBlock(tokens, { ...viewer, session: true })).toBeUndefined()
    const groups = settingsGroups(undefined, viewer)
    expect(groups.find((g) => g.id === 'org')?.panes.map((p) => p.id)).toContain('members')
    // Audit log and org tokens are listed (as tabs of their section) only with their permission.
    const orgPanes = (perms: string[]) =>
      ['members', 'security'].flatMap((s) =>
        sectionPanes(s as 'members', undefined, { ...viewer, perms }).map((p) => p.id),
      )
    expect(orgPanes(['org:read'])).not.toContain('audit')
    expect(orgPanes(['org:read'])).not.toContain('org-tokens')
    expect(orgPanes(['org:read', 'audit:read', 'tokens:manage'])).toEqual(
      expect.arrayContaining(['audit', 'org-tokens']),
    )
    // No permission at all in the org: the org group is hidden.
    expect(settingsGroups(undefined, { ...viewer, perms: [] }).map((g) => g.id)).toEqual([
      'site',
      'you',
      'adnek',
    ])
  })

  // UX-09: sections share one ledger row, so an owner sees at most 15 rows (All settings included).
  it('keeps the settings ledger at 15 rows or fewer', () => {
    const owner = {
      perms: ['org:read', 'members:read', 'members:manage', 'audit:read', 'tokens:manage'],
      session: true,
      orgName: 'Acme',
    }
    const rows = settingsGroups(undefined, owner).flatMap((g) => g.panes)
    expect(1 + rows.length).toBeLessThanOrEqual(15)
    expect(rows.map(rowLabel)).toEqual(expect.arrayContaining(['Notifications', 'Security']))
    expect(sectionPanes('notifications', undefined, owner).map((p) => p.id)).toEqual([
      'alerts',
      'webhooks',
      'reports',
      'channels',
    ])
  })

  it('shows the Instance group to instance admins with a browser session only', () => {
    const owner = { perms: ['org:read', 'audit:read'], session: true, orgName: 'Acme' }
    const ids = (a: typeof owner & { instanceAdmin?: boolean }) =>
      settingsGroups(undefined, a).map((g) => g.id)
    expect(ids(owner)).not.toContain('instance') // an org owner never sees it
    expect(ids({ ...owner, instanceAdmin: true })).toEqual([
      'site',
      'org',
      'you',
      'instance',
      'adnek',
    ])
    expect(ids({ ...owner, instanceAdmin: true, session: false })).not.toContain('instance')
  })
})

describe('settings panes of a group', () => {
  it('lists only General, Features and the setup checklist for a group', () => {
    const group = { id: 9, kind: 'group', name: 'Sprona web', features: [] } as never
    const site = visiblePanes(group).filter((p) => p.group === 'site')
    expect(site.map((p) => p.id)).toEqual(['general', 'features', 'setup'])
    // Its Tracking row holds only the checklist.
    expect(sectionPanes('tracking', group).map((p) => p.id)).toEqual(['setup'])
  })
})

describe('settings panes by number of websites and apps', () => {
  const owner = { perms: ['org:read'], session: true, orgName: 'Acme' }
  const site = { id: 1, kind: 'website', name: 'Shop', features: [] } as never
  const ids = (siteCount: number | undefined, s?: never) =>
    visiblePanes(s, { ...owner, siteCount }).map((p) => p.id)

  it('lists no website-or-app panes and no cross-site recognition with none', () => {
    expect(settingsGroups(undefined, { ...owner, siteCount: 0 }).map((g) => g.id)).not.toContain(
      'site',
    )
    expect(ids(0).filter((id) => paneById(id)?.group === 'site')).toEqual([])
    expect(ids(0)).not.toContain('org-privacy')
    // Scheduled reports and alert channels report on websites and apps: nothing to set up before one.
    expect(ids(0)).not.toContain('reports')
    expect(ids(0)).not.toContain('channels')
    expect(ids(1, site)).toEqual(expect.arrayContaining(['reports', 'channels']))
  })

  it('lists the site panes with one, cross-site recognition only from two', () => {
    expect(ids(1, site)).toEqual(expect.arrayContaining(['general', 'tracking', 'privacy']))
    expect(ids(1, site)).not.toContain('org-privacy')
    expect(ids(2, site)).toContain('org-privacy')
    // Unknown while loading: nothing is hidden yet.
    expect(ids(undefined)).toEqual(expect.arrayContaining(['general', 'org-privacy']))
  })

  it('never repeats the section title in its first tab', () => {
    const all = { ...owner, perms: ['org:read', 'members:read', 'members:manage'], siteCount: 2 }
    for (const section of Object.keys(SECTION_LABELS) as (keyof typeof SECTION_LABELS)[]) {
      const first = sectionPanes(section, site, all)[0]
      if (first) expect(first.tab ?? first.label).not.toBe(SECTION_LABELS[section])
    }
  })
})
