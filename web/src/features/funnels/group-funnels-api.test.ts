import { describe, expect, it } from 'vitest'
import { moveStep } from './funnels-api'
import {
  fromRows,
  groupFunnelErrors,
  groupStepName,
  groupStepRule,
  groupStepsSummary,
  hasGroupErrors,
  newFunnelRows,
  nextRow,
  type StepRow,
  sameDayOnly,
  toFigures,
  toRows,
  withSite,
} from './group-funnels-api'

const row = (p: Partial<StepRow>): StepRow => ({
  uid: 0,
  site_id: 1,
  kind: 'any',
  path: '',
  label: '',
  ...p,
})

describe('group-funnels-api', () => {
  it('starts on the first two members and adds steps on the previous step’s site', () => {
    const [a, b] = newFunnelRows([4, 9])
    expect([a?.site_id, b?.site_id]).toEqual([4, 9])
    expect(newFunnelRows([4]).map((r) => r.site_id)).toEqual([4, 4])
    expect(nextRow(row({ site_id: 9, kind: 'goal', goal_id: 3 }), [4, 9])).toMatchObject({
      site_id: 9,
      kind: 'any',
    })
    expect(nextRow(undefined, [4, 9]).site_id).toBe(4)
  })

  it('clears the goal when a step changes its site', () => {
    const r = row({ site_id: 1, kind: 'goal', goal_id: 7 })
    expect(withSite(r, 2)).toMatchObject({ site_id: 2, kind: 'goal', goal_id: undefined })
    expect(withSite(r, 1)).toBe(r)
    expect(groupFunnelErrors({ name: 'x', steps: [withSite(r, 2)] }).steps).toEqual([
      'Choose a goal.',
    ])
  })

  it('reorders rows and keeps each row’s fields', () => {
    const rows = [
      row({ uid: 1, site_id: 1 }),
      row({ uid: 2, site_id: 2, kind: 'path', path: '/a' }),
    ]
    expect(moveStep(rows, 1, 0).map((r) => [r.uid, r.site_id, r.path])).toEqual([
      [2, 2, '/a'],
      [1, 1, ''],
    ])
  })

  it('mirrors the API rules per step', () => {
    const e = groupFunnelErrors({
      name: ' ',
      steps: [
        row({ kind: 'goal' }),
        row({ kind: 'path', path: 'blog' }),
        row({ kind: 'path', path: ` /${'a'.repeat(1024)}` }),
        row({ kind: 'path', path: '' }),
        row({ label: 'x'.repeat(101) }),
        row({ kind: 'path', path: '/blog/', label: 'Read' }),
      ],
    })
    expect(e.name).toBe('Enter a name.')
    expect(e.steps).toEqual([
      'Choose a goal.',
      'Paths start with “/”, e.g. /pricing.',
      'Use at most 1,024 characters.',
      'Enter a path.',
      'Labels have at most 100 characters.',
      undefined,
    ])
    expect(hasGroupErrors(e)).toBe(true)
    expect(hasGroupErrors(groupFunnelErrors({ name: 'ok', steps: [row({}), row({})] }))).toBe(false)
  })

  it('sends only the field of the step kind and reads it back', () => {
    const steps = fromRows([
      row({ site_id: 1, kind: 'path', path: ' /blog/ ', goal_id: 5, label: ' Read ' }),
      row({ site_id: 2, kind: 'goal', goal_id: 7, path: '/stale' }),
      row({ site_id: 3, kind: 'any', path: '/stale' }),
    ])
    expect(steps).toEqual([
      { site_id: 1, path: '/blog/', label: 'Read' },
      { site_id: 2, goal_id: 7 },
      { site_id: 3 },
    ])
    expect(toRows(steps).map((r) => r.kind)).toEqual(['path', 'goal', 'any'])
  })

  it('describes steps with their site and never uses the rounded rate', () => {
    const names = {
      siteName: (id: number) => (id === 1 ? 'Acme Blog' : 'Acme Shop'),
      goalName: (id: number) => (id === 7 ? 'Purchase' : undefined),
    }
    const steps = [{ site_id: 1, path: '/blog/' }, { site_id: 2, goal_id: 7 }, { site_id: 2 }]
    expect(groupStepsSummary(steps, names)).toBe(
      'Acme Blog /blog/ → Acme Shop Purchase → Acme Shop',
    )
    expect(groupStepRule(steps[0] as (typeof steps)[number], names)).toBe(
      'Acme Blog · Page starts with /blog/',
    )
    expect(groupStepRule(steps[1] as (typeof steps)[number], names)).toBe(
      'Acme Shop · Goal Purchase',
    )
    expect(groupStepName(steps[2] as (typeof steps)[number], names)).toBe('Any page')
    const f = toFigures({
      steps: [
        { site_id: 1, people: 3, rate: 100 },
        { site_id: 2, people: 1, rate: 33.3 },
      ],
    })
    expect(f).toMatchObject({ entered: 3, completed: 1, total: 3 })
    expect(f.steps[1]).toEqual({ count: 1, from_first: 1 / 3, median_seconds_to_next: null })
    expect(sameDayOnly({ cookieless: true, consented: false, user_ids: false })).toBe(true)
    expect(sameDayOnly({ cookieless: true, consented: true, user_ids: false })).toBe(false)
  })
})
