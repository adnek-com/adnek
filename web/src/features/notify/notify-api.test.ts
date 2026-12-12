import { describe, expect, it } from 'vitest'
import {
  type AlertPreview,
  alertErrors,
  type Delivery,
  deliveryStatus,
  previewSummary,
  ruleText,
} from './notify-api'
import { reportErrors, scheduleText } from './reports-pane'

describe('ruleText', () => {
  it('matches the server wording', () => {
    expect(ruleText({ condition: 'below', threshold: 100, period: 'day' }, 'Visits', false)).toBe(
      'Visits below 100 per day',
    )
    expect(
      ruleText({ condition: 'change_pct_up', threshold: 5, period: 'week' }, 'Bounce rate', true),
    ).toBe('Bounce rate up 5 pp vs previous week')
    expect(
      ruleText({ condition: 'change_pct_down', threshold: 20, period: 'hour' }, 'Visits', false),
    ).toBe('Visits down 20 % vs previous hour')
  })
})

describe('previewSummary', () => {
  const p = (fired: boolean[]): AlertPreview => ({
    days: 30,
    fires: fired.filter(Boolean).length,
    points: fired.map((f, i) => ({
      start: `2026-12-0${i + 1}T00:00:00Z`,
      value: 1,
      fired: f,
      holds: f,
    })),
  })
  it('says how often and when, in words', () => {
    expect(previewSummary(p([false, false]), 'day').headline).toBe(
      'Would not have fired in the last 30 days.',
    )
    const s = previewSummary(p([false, true, false, true]), 'day')
    expect(s.headline).toBe('Would have fired 2 times in the last 30 days.')
    expect(s.when).toBe('Fired on 2 Dec, 4 Dec.')
    expect(previewSummary(p([true]), 'week').headline).toBe(
      'Would have fired once in the last 12 weeks.',
    )
  })
})

describe('alertErrors', () => {
  const ok = {
    name: 'Drop',
    metric: 'visits',
    threshold: '100',
    condition: 'below' as const,
    members: [1],
    channels: [],
  }
  it('accepts a complete rule', () => expect(alertErrors(ok)).toEqual({}))
  it('needs a target, a number and a positive change', () => {
    expect(alertErrors({ ...ok, members: [] }).targets).toMatch(/at least one/)
    expect(alertErrors({ ...ok, threshold: 'x' }).threshold).toBe('Enter a number.')
    expect(alertErrors({ ...ok, condition: 'change_pct_up', threshold: '0' }).threshold).toMatch(
      /more than 0/,
    )
    expect(alertErrors({ ...ok, threshold: '1,5' })).toEqual({})
  })
})

describe('deliveryStatus', () => {
  const d = (status: string, attempts = 0, error = ''): Delivery =>
    ({ status, attempts, error }) as unknown as Delivery
  it('never relies on colour alone', () => {
    expect(deliveryStatus(d('sent'))).toMatchObject({ icon: '✓', text: 'Sent' })
    expect(deliveryStatus(d('pending', 2)).text).toBe('Retrying (2 of 5)')
    expect(deliveryStatus(d('failed', 1, 'example.com answered 404')).text).toBe(
      'Failed: example.com answered 404',
    )
  })
})

describe('reports', () => {
  it('describes the schedule', () => {
    expect(scheduleText({ period: 'weekly', send_hour: 8, timezone: 'Europe/Berlin' })).toBe(
      'Weekly · Monday 08:00 Europe/Berlin',
    )
    expect(scheduleText({ period: 'monthly', send_hour: 23, timezone: 'UTC' })).toBe(
      'Monthly · 1st 23:00 UTC',
    )
  })
  it('validates sections and recipients', () => {
    const f = {
      name: 'Weekly',
      site_ids: [1],
      sections: [{ kind: 'top' as const, metrics: ['visits'] }],
      period: 'weekly' as const,
      send_hour: 8,
      timezone: 'UTC',
      csv: false,
      pdf: false,
      member_ids: [],
      enabled: true,
    }
    const e = reportErrors(f)
    expect(e.sections).toMatch(/dimension/)
    expect(e.members).toMatch(/recipient/)
  })
})
