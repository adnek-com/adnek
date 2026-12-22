import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { renderHook } from '@testing-library/react'
import { createElement, type ReactNode } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { type ApiError, api, setApiErrorHandler } from '@/lib/api/client'
import {
  type AlertPreview,
  alertErrors,
  type Delivery,
  deliveryStatus,
  kindOf,
  previewSummary,
  ruleText,
  suggestedName,
  useDeleteAlert,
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
  it('checks hours, sensitivity and minimum change', () => {
    const stopped = { ...ok, condition: 'tracking_stopped' as const }
    expect(alertErrors({ ...stopped, threshold: '6' })).toEqual({})
    expect(alertErrors({ ...stopped, threshold: '1.5' }).threshold).toMatch(/whole hours/)
    expect(alertErrors({ ...stopped, threshold: '73' }).threshold).toMatch(/whole hours/)
    const unusual = { ...ok, condition: 'unusual' as const, threshold: '3', minChange: '10' }
    expect(alertErrors(unusual)).toEqual({})
    expect(alertErrors({ ...unusual, threshold: '0' }).threshold).toMatch(/sensitivity/)
    expect(alertErrors({ ...unusual, minChange: '0' }).minChange).toMatch(/minimum change/)
  })
})

describe('ruleText for unusual and tracking stopped', () => {
  it('matches the server wording', () => {
    expect(
      ruleText({ condition: 'tracking_stopped', threshold: 6, period: 'hour' }, 'Visits', false),
    ).toBe('No events for 6 hours')
    expect(
      ruleText({ condition: 'tracking_stopped', threshold: 1, period: 'hour' }, 'Visits', false),
    ).toBe('No events for 1 hour')
    expect(ruleText({ condition: 'unusual', threshold: 3, period: 'day' }, 'Visits', false)).toBe(
      'Visits unusual for this weekday',
    )
    expect(ruleText({ condition: 'unusual', threshold: 3, period: 'hour' }, 'Visits', false)).toBe(
      'Visits unusual for this hour of the week',
    )
  })
  it('maps conditions to kinds', () => {
    expect(kindOf('below')).toBe('threshold')
    expect(kindOf('unusual')).toBe('unusual')
    expect(kindOf('tracking_stopped')).toBe('stopped')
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

describe('suggestedName', () => {
  it('follows the alert type while the person has not edited the name', () => {
    // Start from: Error spike, then the type "A new error group appears".
    const spike = suggestedName('', '', 'Error spike')
    expect(spike).toBe('Error spike')
    expect(suggestedName(spike, 'Error spike', 'New error groups')).toBe('New error groups')
    // An edited name stays.
    expect(suggestedName('Checkout errors', 'Error spike', 'New error groups')).toBe(
      'Checkout errors',
    )
    expect(suggestedName('  ', 'Error spike', 'New error groups')).toBe('New error groups')
  })
})

describe('deleting an alert', () => {
  afterEach(() => setApiErrorHandler(() => {}))

  it('reports a failure with its problem type to the app-wide handler', async () => {
    const seen: ApiError[] = []
    setApiErrorHandler((e) => seen.push(e))
    vi.spyOn(api, 'DELETE').mockResolvedValue({
      error: { type: 'reauth_required', detail: 'Confirm it’s you.' },
      response: new Response(null, { status: 401 }),
    } as never)
    const qc = new QueryClient()
    const wrapper = ({ children }: { children: ReactNode }) =>
      createElement(QueryClientProvider, { client: qc }, children)
    const { result } = renderHook(() => useDeleteAlert(3), { wrapper })
    await expect(result.current.mutateAsync(9)).rejects.toThrow('Confirm it’s you.')
    expect(seen.map((e) => [e.status, e.type])).toEqual([[401, 'reauth_required']])
  })
})
