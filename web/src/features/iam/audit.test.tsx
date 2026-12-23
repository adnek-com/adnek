import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api/client'
import { type AuditEvent, auditParams, exportAuditCsv } from './api'
import { AuditPane, actionLabel, eventLabel, InstanceAuditPane, orgLabel } from './audit'

// Radix measures with ResizeObserver, which jsdom lacks.
globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}
// A desktop-width viewport and content column: the table, not the phone list rows (DataTable listRow
// measures its own width).
HTMLElement.prototype.getBoundingClientRect = () => ({ width: 900 }) as DOMRect
globalThis.matchMedia ??= ((query: string) => ({
  matches: query.includes('min-width'),
  addEventListener() {},
  removeEventListener() {},
})) as unknown as typeof matchMedia

const EVENTS: AuditEvent[] = [
  {
    id: 2,
    occurred_at: '2026-12-10T10:00:00Z',
    actor: {
      type: 'user',
      id: 1,
      label: 'ada@acme.example',
      name: 'Ada',
      credential_type: 'session',
    },
    action: 'member.role_changed',
    target_type: 'user',
    target_id: '5',
    outcome: 'success',
    ip: '192.0.2.0/24',
    user_agent: 'Firefox on Linux',
    details: { from: 'viewer', to: 'analyst', visitor_data: false },
  },
  {
    id: 1,
    occurred_at: '2026-12-09T10:00:00Z',
    actor: {
      type: 'service_account',
      id: 3,
      label: 'deploy-bot',
      name: 'deploy-bot',
      credential_type: 'service_token',
      credential_id: 9,
    },
    action: 'authz.denied',
    outcome: 'denied',
    details: { permission: 'members:manage' },
  },
]

function renderPane() {
  const qc = new QueryClient({
    defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY, retry: false } },
  })
  const org = {
    id: 7,
    name: 'Acme',
    role: 'admin',
    permissions: ['org:read', 'audit:read', 'members:read'],
  }
  qc.setQueryData(['me'], { credential_type: 'session', user: { id: 1 }, orgs: [org] })
  qc.setQueryData(['sites'], { sites: [] })
  qc.setQueryData(['org', 7, 'members'], {
    members: [{ user_id: 5, name: 'Bea', email: 'bea@acme.example' }],
  })
  qc.setQueryData(['org', 7, 'audit', 'verify'], { ok: true, events: 1200 })
  qc.setQueryData(['org', 7, 'audit', { actor: '', days: 30, failuresOnly: false }], {
    pages: [{ events: EVENTS, next_cursor: 'abc' }],
    pageParams: [''],
  })
  return render(
    <QueryClientProvider client={qc}>
      <TooltipProvider>
        <AuditPane />
      </TooltipProvider>
    </QueryClientProvider>,
  )
}

describe('Audit log', () => {
  it('exports through the API client, which sends the sign-in header', async () => {
    const get = vi
      .spyOn(api, 'GET')
      .mockResolvedValue({ data: new Blob(['time']), response: new Response() } as never)
    await exportAuditCsv(7, { days: 30, failuresOnly: true })
    expect(get).toHaveBeenCalledWith(
      '/api/v1/orgs/{org_id}/audit-events/export',
      expect.objectContaining({ parseAs: 'blob' }),
    )
    get.mockRestore()
  })

  it('builds the API filters and the export link from the UI filters', () => {
    const now = Date.parse('2026-12-10T12:00:00Z')
    expect(
      auditParams({ days: 7, actor: ' ada ', action: 'token.', failuresOnly: true }, now),
    ).toEqual({
      from: '2026-12-03T12:00:00.000Z',
      actor: 'ada',
      action: 'token.',
      outcome: ['denied', 'failure'],
    })
    expect(auditParams({ days: 1, actor: '  ' }, now)).toEqual({ from: '2026-12-09T12:00:00.000Z' })
    expect(actionLabel('member.removed')).toBe('Removed a member')
    expect(actionLabel('future.thing')).toBe('future.thing')
  })

  it('lists events with labels, results in words and details on click', async () => {
    renderPane()
    const table = screen.getByRole('table', { name: /Audit log events/ })
    expect(within(table).getByText('Changed a member’s role')).toBeInTheDocument()
    // The machine key only in the row detail (v3 §3).
    expect(within(table).queryByText('member.role_changed')).toBeNull()
    expect(within(table).getByText('Bea')).toBeInTheDocument() // target resolved from the members list
    expect(within(table).getByText('Denied')).toBeInTheDocument() // not colour only
    // Success is the norm: quiet text, no badge (ui-review: a green badge on every row).
    const success = within(table).getByText('Success')
    expect(success.tagName).toBe('SPAN')
    expect(success).toHaveClass('text-fg-subtle')
    expect(within(table).getByText('Denied').className).not.toBe(success.className)
    expect(within(table).getByText('Service account · Service token')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Load more' })).toBeInTheDocument()
    expect(
      screen.getByText('Integrity checked: 1,200 chained events, none changed or deleted.'),
    ).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Export CSV' })).toBeEnabled()

    await userEvent.click(within(table).getByText('Changed a member’s role'))
    const sheet = screen.getByRole('dialog', { name: 'Changed a member’s role' })
    expect(within(sheet).getByText('analyst')).toBeInTheDocument()
    expect(within(sheet).getByText('192.0.2.0/24')).toBeInTheDocument()
    expect(within(sheet).getByText('Browser session')).toBeInTheDocument()
  })

  it('labels the newer event types and groups', () => {
    for (const id of [
      'gdpr.exported',
      'event_webhook.created',
      'annotation.deleted',
      'custom_report.created',
      'custom_dimension.updated',
      'goal.deleted',
      'funnel.updated',
      'segment.created',
      'calculated_metric.deleted',
      'dashboard.updated',
      'report.tested',
      'org.renamed',
      'instance.audit_viewed',
      'cross_site.changed',
      'cross_site.migration_needs_review',
    ])
      expect(actionLabel(id)).not.toBe(id)
    expect(eventLabel({ action: 'site.created', details: { rollup_site_ids: [1, 2] } })).toBe(
      'Added a group',
    )
    expect(
      eventLabel({ action: 'site.created', details: { kind: 'group', site_ids: [1, 2] } }),
    ).toBe('Added a group')
    expect(eventLabel({ action: 'site.created', details: {} })).toBe('Added a website or app')
    expect(orgLabel({ org_id: 3, org_name: 'Beta' })).toBe('Beta')
    expect(orgLabel({ org_id: 3 })).toBe('Organization #3 (deleted)')
    expect(orgLabel({})).toBe('Instance')
  })

  it('instance view: every org with an Organization column and filter, instance export', async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY, retry: false } },
    })
    const org = { id: 7, name: 'Acme', role: 'owner', permissions: ['org:read', 'audit:read'] }
    qc.setQueryData(['me'], {
      credential_type: 'session',
      user: { id: 1, instance_admin: true },
      orgs: [org],
    })
    qc.setQueryData(['sites'], { sites: [] })
    qc.setQueryData(['instance', 'orgs'], [{ id: 8, name: 'Beta' }])
    qc.setQueryData(['instance', 'audit', 'verify', undefined], {
      ok: false,
      events: 40,
      break: {
        seq: 12,
        event_id: 99,
        occurred_at: '2026-01-05T08:00:00Z',
        reason: 'altered',
        event: { ...EVENTS[1], id: 99, occurred_at: '2026-01-05T08:00:00Z' },
      },
    })
    qc.setQueryData(
      ['instance', 'audit', undefined, { actor: '', days: 30, failuresOnly: false }],
      {
        pages: [{ events: [{ ...EVENTS[0], org_id: 8, org_name: 'Beta' }, EVENTS[1]] }],
        pageParams: [''],
      },
    )
    render(
      <QueryClientProvider client={qc}>
        <TooltipProvider>
          <InstanceAuditPane />
        </TooltipProvider>
      </QueryClientProvider>,
    )
    const table = screen.getByRole('table', { name: /Audit log events/ })
    expect(within(table).getByRole('columnheader', { name: 'Organization' })).toBeInTheDocument()
    expect(within(table).getByText('Beta')).toBeInTheDocument()
    expect(within(table).getByText('Instance')).toBeInTheDocument()
    expect(within(table).getByText('User #5')).toBeInTheDocument() // no org member list in this view
    expect(screen.getByRole('combobox', { name: 'Organization' })).toBeInTheDocument()
    // A broken hash chain names the chain and the event's time, in words (not colour only), and opens the event
    // even when it is not on a loaded page.
    expect(screen.getByRole('status')).toHaveTextContent(
      /^Instance-level events: Integrity check failed: the event of .+2026.+ was changed after it was recorded\./,
    )
    expect(screen.getByRole('button', { name: 'Export CSV' })).toBeEnabled()
    await userEvent.click(screen.getByRole('button', { name: 'Show event 99' }))
    expect(within(screen.getByRole('dialog')).getByText('99')).toBeInTheDocument()
  })
})
