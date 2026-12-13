import { afterEach, describe, expect, it } from 'vitest'
import { initI18n } from '@/lib/i18n'
import {
  funnelErrors,
  hasErrors,
  moveStep,
  optionsSummary,
  STEP_FILL,
  spansSites,
  stepRule,
  stepsSummary,
  unitWord,
} from './funnels-api'

describe('funnels-api', () => {
  it('moves steps and ignores moves out of range', () => {
    expect(moveStep(['a', 'b', 'c'], 2, 0)).toEqual(['c', 'a', 'b'])
    expect(moveStep(['a', 'b', 'c'], 0, 1)).toEqual(['b', 'a', 'c'])
    const same = ['a', 'b']
    expect(moveStep(same, 0, -1)).toBe(same)
    expect(moveStep(same, 1, 2)).toBe(same)
  })

  it('mirrors the API rules per step', () => {
    const e = funnelErrors({
      name: ' ',
      steps: [
        { type: 'path_equals', value: 'pricing' },
        { type: 'event_name', value: 'signup' },
        { type: 'goal_id', value: '' },
        { type: 'path_starts_with', value: '' },
      ],
    })
    expect(e.name).toBe('Enter a name.')
    expect(e.steps).toEqual([
      'Paths start with “/”, e.g. /pricing.',
      undefined,
      'Choose a goal.',
      'Enter a path.',
    ])
    expect(hasErrors(e)).toBe(true)
    expect(
      hasErrors(
        funnelErrors({
          name: 'ok',
          steps: [
            { type: 'path_equals', value: '/' },
            { type: 'goal_id', value: '3' },
          ],
        }),
      ),
    ).toBe(false)
  })

  it('fills every step in the one series colour (one series, one colour)', () => {
    expect(STEP_FILL).toBe('bg-series-1')
  })

  it('describes steps and options in words', () => {
    const goal = (id: number) => (id === 7 ? 'Signup' : undefined)
    const steps = [
      { type: 'path_equals' as const, value: '/', label: 'Home' },
      { type: 'goal_id' as const, value: '7' },
      { type: 'event_name' as const, value: 'paid' },
    ]
    expect(stepsSummary(steps, goal)).toBe('Home → Signup → paid')
    expect(stepRule(steps[1] as (typeof steps)[number], goal)).toBe('Goal Signup')
    expect(stepRule({ type: 'path_starts_with', value: '/docs' })).toBe('Page starts with /docs')
    expect(optionsSummary({ mode: 'same_visit', window_seconds: 0 })).toBe('Same visit')
    expect(
      optionsSummary({ mode: 'across_visits', window_seconds: 86400, strict_order: true }),
    ).toBe('Across visits · Within 1 day · steps directly in a row')
  })
})

describe('funnels-api in German', () => {
  afterEach(() => initI18n('en'))

  it('translates the time limit and the people unit', async () => {
    await initI18n('de')
    expect(optionsSummary({ mode: 'same_visit', window_seconds: 86400 })).toContain(
      'Zeitlimit: ', // module-level window labels stay in the language of the first import
    )
    expect(unitWord('people')).toBe('Personen')
  })
})

describe('funnels on a group', () => {
  it('names the step’s website or app and needs Across visits only across two of them', () => {
    const name = (id: number) => (id === 2 ? 'Shop' : undefined)
    expect(stepRule({ type: 'path_equals', value: '/cart', site_id: 2 }, undefined, name)).toBe(
      'Shop · Page is /cart',
    )
    expect(stepRule({ type: 'path_equals', value: '/cart' }, undefined, name)).toBe('Page is /cart')
    expect(spansSites([{ site_id: 1 }, { site_id: 1 }, {}])).toBe(false)
    expect(spansSites([{ site_id: 1 }, { site_id: 2 }])).toBe(true)
  })
})
