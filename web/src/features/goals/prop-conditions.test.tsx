import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { api, type Site } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import { propMetric } from '@/lib/metrics'
import { FunnelSheet } from '../funnels/funnel-builder'
import { funnelErrors } from '../funnels/funnels-api'
import { type Goal, goalFilters, matchSummary } from './goals-api'
import { GoalEditorSheet } from './goals-pane'

import {
  conditionsError,
  conditionsSummary,
  MAX_CONDITIONS,
  type PropCondition,
  PropConditions,
} from './prop-conditions'

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}

function Harness({ onChange }: { onChange: (c: PropCondition[]) => void }) {
  const [cs, setCs] = useState<PropCondition[]>([])
  return (
    <PropConditions
      label="Conditions"
      conditions={cs}
      keys={['plan', 'src']}
      onChange={(next) => {
        setCs(next)
        onChange(next)
      }}
    />
  )
}

describe('PropConditions', () => {
  it('adds, fills and removes rows, suggests keys and stops at the limit', async () => {
    const user = userEvent.setup()
    const changed = vi.fn()
    const { container } = render(<Harness onChange={changed} />)
    expect(
      [...container.querySelectorAll('datalist option')].map((o) => o.getAttribute('value')),
    ).toEqual(['plan', 'src'])
    await user.click(screen.getByRole('button', { name: 'Only when a property matches…' }))
    await user.type(screen.getByRole('combobox', { name: 'Property 1' }), 'plan')
    await user.type(screen.getByRole('textbox', { name: 'Condition 1 value' }), 'pro')
    expect(changed).toHaveBeenLastCalledWith([{ key: 'plan', op: 'eq', value: 'pro' }])
    for (let i = 1; i < MAX_CONDITIONS; i++)
      await user.click(screen.getByRole('button', { name: 'Add condition' }))
    expect(screen.queryByRole('button', { name: 'Add condition' })).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Remove condition 1' }))
    expect(changed.mock.lastCall?.[0]).toHaveLength(MAX_CONDITIONS - 1)
  })

  it('validates keys and values like the API', () => {
    expect(conditionsError([{ key: 'plan', op: 'eq', value: 'pro' }])).toBeUndefined()
    expect(conditionsError([{ key: "a'] OR 1=1", op: 'eq', value: 'x' }])).toMatch(/letters/)
    expect(conditionsError([{ key: 'plan', op: 'eq', value: '' }])).toMatch(/value/)
  })
})

describe('goal and step helpers', () => {
  const cs: PropCondition[] = [{ key: 'plan', op: 'eq', value: 'pro' }]
  it('turns conditions into same-event preview filters and words', () => {
    expect(goalFilters('event_name', 'sub', cs)).toEqual([
      { dimension: 'event_name', op: 'eq', values: ['sub'] },
      { dimension: 'props.plan', op: 'eq', values: ['pro'] },
    ])
    expect(goalFilters('path_matches', '/blog/*')).toBeUndefined()
    expect(conditionsSummary(cs)).toBe('plan is pro')
    expect(matchSummary({ match_type: 'event_name', match_value: 'sub', conditions: cs })).toBe(
      'Custom event is sub · plan is pro',
    )
    expect(propMetric('sum:props.duration_min')).toEqual({ agg: 'sum', key: 'duration_min' })
    expect(propMetric('sum:props.x y')).toBeUndefined()
  })
  it('reports a bad step condition', () => {
    const e = funnelErrors({
      name: 'F',
      steps: [
        { type: 'path_matches', value: '/docs/*' },
        { type: 'event_name', value: 'done', conditions: [{ key: '', op: 'eq', value: 'x' }] },
      ],
    })
    expect(e.steps[0]).toBeUndefined()
    expect(e.steps[1]).toMatch(/letters/)
  })
})

describe('FunnelSheet event step conditions', () => {
  beforeEach(() => {
    vi.spyOn(api, 'GET').mockResolvedValue({
      data: { keys: [{ key: 'plan', events: 3 }] },
      response: new Response(null, { status: 200 }),
    } as never)
  })

  it('saves the conditions of an event step', async () => {
    const post = vi.spyOn(api, 'POST').mockImplementation(((
      path: string,
      init: { body: unknown },
    ) =>
      Promise.resolve({
        data:
          path === '/api/v1/sites/{id}/funnels'
            ? { id: 9, name: 'Sub', ...(init.body as object) }
            : { columns: [], rows: [], steps: [] },
        response: new Response(null, { status: 200 }),
      })) as never)
    const user = userEvent.setup()
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    qc.setQueryData(keys.goals(1), { goals: [] })
    const saved = vi.fn()
    render(
      <QueryClientProvider client={qc}>
        <FunnelSheet
          site={{ id: 1, org_id: 1, name: 'App', timezone: 'UTC' } as Site}
          target={{
            template: {
              name: 'Sub',
              steps: [
                { type: 'event_name', value: 'signup' },
                { type: 'event_name', value: 'subscription_started' },
              ],
            },
          }}
          onClose={() => {}}
          onSaved={saved}
        />
      </QueryClientProvider>,
    )
    const adds = screen.getAllByRole('button', { name: 'Only when a property matches…' })
    await user.click(adds[1] as HTMLElement)
    await user.type(screen.getByRole('combobox', { name: 'Property 1' }), 'plan')
    await user.type(screen.getByRole('textbox', { name: 'Condition 1 value' }), 'pro')
    await user.click(screen.getByRole('button', { name: 'Create funnel' }))
    await waitFor(() => expect(saved).toHaveBeenCalled())
    const call = post.mock.calls.find((c) => c[0] === '/api/v1/sites/{id}/funnels')
    const body = (call?.[1] as { body: { steps: { conditions?: PropCondition[] }[] } } | undefined)
      ?.body ?? { steps: [] }
    expect(body.steps[0]?.conditions).toBeUndefined()
    expect(body.steps[1]?.conditions).toEqual([{ key: 'plan', op: 'eq', value: 'pro' }])
  })
})

describe('GoalEditorSheet event goal conditions', () => {
  it('saves conditions and keeps the value mode', async () => {
    vi.spyOn(api, 'GET').mockResolvedValue({
      data: { keys: [{ key: 'plan', events: 3 }] },
      response: new Response(null, { status: 200 }),
    } as never)
    const patch = vi.spyOn(api, 'PATCH').mockImplementation(((_: string, init: { body: object }) =>
      Promise.resolve({
        data: { ...goal, ...init.body },
        response: new Response(null, { status: 200 }),
      })) as never)
    const goal = {
      id: 4,
      site_id: 1,
      name: 'Pro',
      match_type: 'event_name',
      match_value: 'subscription_started',
      value: null,
      value_mode: 'event',
      archived: false,
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
    } as unknown as Goal
    const user = userEvent.setup()
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    render(
      <QueryClientProvider client={qc}>
        <GoalEditorSheet
          site={{ id: 1, org_id: 1, name: 'App', timezone: 'UTC', currency: 'EUR' } as Site}
          goal={goal}
          open
          onOpenChange={() => {}}
        />
      </QueryClientProvider>,
    )
    expect(screen.getByText(/Revenue is the value sent with the event/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Only when a property matches…' }))
    await user.type(screen.getByRole('combobox', { name: 'Property 1' }), 'plan')
    await user.type(screen.getByRole('textbox', { name: 'Condition 1 value' }), 'pro')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(patch).toHaveBeenCalled())
    const body =
      (patch.mock.calls[0]?.[1] as { body: Record<string, unknown> } | undefined)?.body ?? {}
    expect(body.conditions).toEqual([{ key: 'plan', op: 'eq', value: 'pro' }])
    expect(body.value_mode).toBe('event')
  })
})
