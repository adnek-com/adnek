import { describe, expect, it } from 'vitest'
import { goalErrors, goalMetric, matchSummary } from './goals-api'

const ok = { name: 'Signup', match_type: 'path_equals', match_value: '/signup', value: '' }

describe('goals', () => {
  it('mirrors the API validation', () => {
    expect(goalErrors(ok)).toEqual({})
    expect(goalErrors({ ...ok, value: '9,99' })).toEqual({})
    expect(goalErrors({ ...ok, match_type: 'event_name', match_value: 'signup' })).toEqual({})
    expect(goalErrors({ ...ok, name: '  ' }).name).toBeDefined()
    expect(goalErrors({ ...ok, name: 'x'.repeat(101) }).name).toBeDefined()
    expect(goalErrors({ ...ok, match_value: 'signup' }).match_value).toMatch('/')
    expect(goalErrors({ ...ok, match_type: 'path_contains', match_value: '' }).match_value).toBe(
      'Enter a path.',
    )
    expect(goalErrors({ ...ok, value: '-1' }).value).toBeDefined()
    expect(goalErrors({ ...ok, value: 'abc' }).value).toBeDefined()
    // Visit goals take a whole number; manual goals nothing.
    expect(goalErrors({ ...ok, match_type: 'visit_duration', match_value: '120' })).toEqual({})
    expect(
      goalErrors({ ...ok, match_type: 'visit_duration', match_value: '86401' }).match_value,
    ).toBeDefined()
    expect(
      goalErrors({ ...ok, match_type: 'pages_per_visit', match_value: '2.5' }).match_value,
    ).toBe('Enter a whole number from 1 to 1,000.')
    expect(goalErrors({ ...ok, match_type: 'manual', match_value: '' })).toEqual({})
  })

  it('names metrics and matches', () => {
    expect(goalMetric(7, 'conversion_rate')).toBe('goal:7:conversion_rate')
    expect(matchSummary({ match_type: 'event_name', match_value: 'signup' })).toBe(
      'Custom event is signup',
    )
    expect(matchSummary({ match_type: 'visit_duration', match_value: '90' })).toBe(
      'Visit lasts at least 90 seconds',
    )
    expect(matchSummary({ id: 4, match_type: 'manual', match_value: '' })).toBe(
      "Tracker command adnek('goal', 4)",
    )
  })
})
