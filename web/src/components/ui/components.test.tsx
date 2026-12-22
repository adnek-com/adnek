import { act, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type * as React from 'react'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { presets } from '@/lib/calendar'
import { computeDelta } from '@/lib/compare'
import { CodeBlock } from './code-block'
import { paletteFilter } from './command-palette'
import { DataTable } from './data-table'
import { RangePanel } from './date-range-picker'
import { Delta } from './delta'
import { Dialog, DialogContent, DialogTitle } from './dialog'
import { FilterChip } from './filter-chip'
import { Field, Input } from './input'
import { KpiItem, KpiStrip } from './kpi-strip'
import { Popover, PopoverContent } from './popover'
import { SegmentedControl } from './segmented-control'
import { Select } from './select'
import { Toaster, toast } from './toast'
import { TooltipProvider } from './tooltip'

const wrap = (ui: React.ReactElement) => render(<TooltipProvider>{ui}</TooltipProvider>)

interface Row {
  page: string
  visitors: number
}
const rows: Row[] = [
  { page: '/b', visitors: 20 },
  { page: '/a', visitors: 50 },
  { page: '/c', visitors: 30 },
]
const columns = [
  { id: 'page', header: 'Page', kind: 'dimension' as const, value: (r: Row) => r.page },
  { id: 'visitors', header: 'Visitors', kind: 'metric' as const, value: (r: Row) => r.visitors },
]

describe('DataTable', () => {
  it('sorts by the first metric descending and toggles via the header (aria-sort)', async () => {
    wrap(<DataTable caption="Pages" rows={rows} rowId={(r) => r.page} columns={columns} />)
    const bodyRows = () => screen.getAllByRole('row').slice(1)
    expect(bodyRows().map((r) => within(r).getByRole('rowheader').textContent)).toEqual([
      '/a',
      '/c',
      '/b',
    ])
    const header = screen.getByRole('columnheader', { name: /Visitors/ })
    expect(header).toHaveAttribute('aria-sort', 'descending')
    await userEvent.click(within(header).getByRole('button'))
    expect(header).toHaveAttribute('aria-sort', 'ascending')
    expect(bodyRows().map((r) => within(r).getByRole('rowheader').textContent)).toEqual([
      '/b',
      '/c',
      '/a',
    ])
  })

  it('keyboard: one tab stop, arrows move, Enter filters, Shift+Enter opens detail', async () => {
    const activate = vi.fn()
    const detail = vi.fn()
    wrap(
      <DataTable
        caption="Pages"
        rows={rows}
        rowId={(r) => r.page}
        columns={columns}
        onRowActivate={activate}
        onRowDetail={detail}
      />,
    )
    // Tab order: the two sortable headers, then the table body as one stop.
    await userEvent.tab()
    await userEvent.tab()
    await userEvent.tab()
    const first = screen.getAllByRole('row')[1] as HTMLElement
    expect(first).toHaveFocus()
    await userEvent.keyboard('{ArrowDown}')
    expect(screen.getAllByRole('row')[2]).toHaveFocus()
    await userEvent.keyboard('{Enter}')
    expect(activate).toHaveBeenCalledWith({ page: '/c', visitors: 30 })
    await userEvent.keyboard('{Shift>}{Enter}{/Shift}')
    expect(detail).toHaveBeenCalledWith({ page: '/c', visitors: 30 })
    // Assistive tech hears the gestures with the row.
    expect(first).toHaveAttribute('aria-keyshortcuts', 'Enter Shift+Enter')
    // Only the active row is in the tab order.
    expect(screen.getAllByRole('row').filter((r) => r.tabIndex === 0)).toHaveLength(1)
  })

  it('switches to list rows by its own width, not the viewport', () => {
    const width = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect')
    const table = (w: number) => {
      width.mockReturnValue({ width: w } as DOMRect)
      return wrap(
        <DataTable
          caption="Pages"
          rows={rows}
          rowId={(r) => r.page}
          columns={columns}
          listRow={{ secondary: (r) => r.visitors }}
        />,
      )
    }
    const wide = table(1000)
    expect(screen.getByRole('table')).toBeInTheDocument()
    wide.unmount()
    table(300)
    expect(screen.queryByRole('table')).toBeNull()
    expect(screen.getByRole('list', { name: 'Pages' })).toBeInTheDocument()
    width.mockRestore()
  })

  it('shows share of the total and the empty state', () => {
    const { unmount } = wrap(
      <DataTable
        caption="Pages"
        rows={rows}
        rowId={(r) => r.page}
        columns={columns}
        share={{ value: (r) => r.visitors, total: 200 }}
      />,
    )
    expect(screen.getByText('25%')).toBeInTheDocument() // 50 of 200, not of the top row
    unmount()
    wrap(<DataTable caption="Pages" rows={[]} rowId={(r: Row) => r.page} columns={columns} />)
    expect(screen.getByText('No data for this period')).toBeInTheDocument()
  })

  it('hides a responsive column in the header, body and totals row alike', () => {
    wrap(
      <DataTable
        caption="Pages"
        rows={rows}
        rowId={(r) => r.page}
        columns={[
          ...columns,
          {
            id: 'visits',
            header: 'Visits',
            kind: 'metric',
            value: (r) => r.visitors,
            className: 'max-md:hidden',
          },
        ]}
        totals={{ visitors: '100', visits: '120' }}
      />,
    )
    const [head, totals, body] = screen.getAllByRole('row') as HTMLElement[]
    for (const row of [head, totals, body])
      expect(row?.querySelectorAll('.max-md\\:hidden')).toHaveLength(1)
  })
})

describe('DataTable settings modes (settings.md §4)', () => {
  it('marks the selected row (aria-current) and shows a trailing chevron instead of ⋯', async () => {
    const open = vi.fn()
    wrap(
      <DataTable
        caption="Goals"
        rows={rows}
        rowId={(r) => r.page}
        columns={columns}
        rowHeight="double"
        selectedId="/c"
        chevron
        onRowActivate={open}
        rowActions={[{ label: 'Delete', onSelect: () => {} }]}
      />,
    )
    const current = screen.getAllByRole('row').filter((r) => r.getAttribute('aria-current'))
    expect(current).toHaveLength(1)
    expect(within(current[0] as HTMLElement).getByRole('rowheader')).toHaveTextContent('/c')
    // Never both: the chevron mode drops the ⋯ menu.
    expect(screen.queryByRole('button', { name: /Actions for/ })).toBeNull()
    await userEvent.click(within(current[0] as HTMLElement).getByRole('rowheader'))
    expect(open).toHaveBeenCalledWith({ page: '/c', visitors: 30 })
  })

  it('renders list rows below 48rem (no table, ⋯ stays reachable)', async () => {
    const open = vi.fn()
    wrap(
      <DataTable
        caption="Members"
        rows={rows}
        rowId={(r) => r.page}
        columns={columns}
        onRowActivate={open}
        selectedId="/a"
        listRow={{ secondary: (r) => `${r.visitors} visitors` }}
        rowActions={[{ label: 'Remove', onSelect: () => {} }]}
      />,
    )
    // jsdom has no matchMedia: the phone layout.
    expect(screen.queryByRole('table')).toBeNull()
    const list = screen.getByRole('list', { name: 'Members' })
    const items = within(list).getAllByRole('listitem')
    expect(items).toHaveLength(3)
    expect(items[0]).toHaveAttribute('aria-current', 'true')
    expect(items[0]).toHaveTextContent('/a50 visitors')
    await userEvent.click(within(items[1] as HTMLElement).getByRole('button', { name: /^\/c/ }))
    expect(open).toHaveBeenCalledWith({ page: '/c', visitors: 30 })
    expect(
      within(items[1] as HTMLElement).getByRole('button', { name: 'Actions for /c' }),
    ).toHaveAttribute('tabindex', '0')
  })

  it('list rows without actions keep the ⋯ slot, so trailing values align', () => {
    wrap(
      <DataTable
        caption="Keys"
        rows={rows}
        rowId={(r) => r.page}
        columns={columns}
        listRow={{ trailing: (r) => (r.page === '/c' ? 'Revoked' : 'Active') }}
        rowActions={[{ label: 'Revoke…', hidden: (r) => r.page === '/c', onSelect: () => {} }]}
      />,
    )
    const items = within(screen.getByRole('list', { name: 'Keys' })).getAllByRole('listitem')
    const revoked = items.find((li) => li.textContent?.includes('Revoked')) as HTMLElement
    expect(within(revoked).queryByRole('button', { name: /Actions for/ })).toBeNull()
    const slot = revoked.querySelector('[data-slot="row-actions"]')
    expect(slot).toHaveAttribute('aria-hidden', 'true')
    expect(slot).toHaveClass('size-7')
  })
})

describe('KPI strip and Delta', () => {
  it('items are toggle buttons with a spoken name including the delta', async () => {
    const onPress = vi.fn()
    const delta = computeDelta({ current: 1124, previous: 1000, unit: 'count' })
    wrap(
      <KpiStrip>
        <KpiItem
          label="Visitors"
          value="1,124"
          delta={delta}
          comparisonLabel="Nov 1 – Nov 30"
          pressed
          onPress={() => {}}
        />
        <KpiItem
          label="Visits"
          value="2,000"
          comparisonLabel="Nov 1 – Nov 30"
          pressed={false}
          onPress={onPress}
        />
      </KpiStrip>,
    )
    const visitors = screen.getByRole('button', {
      name: /^Visitors 1,124, up 12 percent compared to Nov 1 – Nov 30$/,
    })
    expect(visitors).toHaveAttribute('aria-pressed', 'true')
    // Selection is ink, never teal (D9; ui-review: the pressed KPI had a teal bar).
    expect(visitors.className).toContain('aria-pressed:before:bg-primary')
    expect(visitors.className).not.toMatch(/aria-pressed:[^ ]*series/)
    // WCAG 2.5.3 Label in Name: the name starts with the visible text (words separated).
    expect(visitors.getAttribute('aria-label')).toMatch(
      new RegExp(`^${visitors.textContent?.trim()}`),
    )
    await userEvent.click(screen.getByRole('button', { name: /^Visits/ }))
    expect(onPress).toHaveBeenCalled()
  })

  it('a "–" delta is no tab stop of its own: the tile names the reason', async () => {
    const dash = computeDelta({ current: 5, previous: 4, unit: 'count', inProgress: true })
    const up = computeDelta({ current: 5, previous: 4, unit: 'count' })
    wrap(
      <KpiStrip>
        <KpiItem label="Visits" value="5" delta={dash} comparisonLabel="x" onPress={() => {}} />
        <KpiItem label="Visitors" value="5" delta={up} comparisonLabel="x" onPress={() => {}} />
      </KpiStrip>,
    )
    const visits = screen.getByRole('button', {
      name: 'Visits 5, Today is still in progress.',
    })
    // Tab order: Visits tile, Visitors tile, its delta (which keeps the previous-value tooltip).
    await userEvent.tab()
    expect(visits).toHaveFocus()
    await userEvent.tab()
    expect(screen.getByRole('button', { name: /^Visitors 5/ })).toHaveFocus()
    await userEvent.tab()
    expect(document.activeElement).toHaveAttribute('role', 'img')
    expect(document.activeElement).toHaveTextContent('+25%')
  })

  it('never leaves a hole on phones: 3 tiles in one row, 5 with the last spanning both', () => {
    const strip = (n: number) => {
      const { unmount } = wrap(
        <KpiStrip>
          {Array.from({ length: n }, (_, i) => (
            <KpiItem key={String(i)} label={`K${i}`} value="1" comparisonLabel="x" />
          ))}
        </KpiStrip>,
      )
      const cls = screen.getByRole('group').className
      unmount()
      return cls
    }
    expect(strip(1)).toMatch(/(^| )grid-cols-1( |$)/)
    expect(strip(3)).toMatch(/(^| )grid-cols-3( |$)/)
    expect(strip(4)).toMatch(/(^| )grid-cols-2( |$)/)
    expect(strip(4)).not.toContain('col-span-2')
    expect(strip(5)).toMatch(/(^| )grid-cols-2( |$)/)
    expect(strip(5)).toContain('max-md:[&>:last-child]:col-span-2')
  })

  it('the delta has its own row under the value at every width, never on the value line', () => {
    // At 375 px "€10,895" and "+19%" shared the value line and overlapped (jsdom has no layout:
    // the rule is the reserved row plus a delta anchored to it, not to the value line).
    const delta = computeDelta({ current: 10895, previous: 9155, unit: 'count' })
    const { container } = wrap(
      <KpiStrip>
        <KpiItem label="Revenue" value="€10,895" delta={delta} comparisonLabel="x" />
      </KpiStrip>,
    )
    const button = screen.getByRole('button', { name: /^Revenue €10,895/ })
    const row = button.lastElementChild as HTMLElement
    expect(row).toHaveAttribute('aria-hidden', 'true')
    expect(row.className).toMatch(/(^| )flex( |$)/)
    expect(row.className).not.toMatch(/(^| )hidden( |$)/)
    const anchor = container.querySelector('[role="img"]')?.parentElement as HTMLElement
    expect(anchor.className).toBe('absolute bottom-3 left-4')
  })

  it('without a comparison there is no delta row; a flat sparkline is not drawn', () => {
    const { container } = wrap(
      <KpiStrip>
        <KpiItem label="Visits" value="5" comparisonLabel="" sparkline={[1, 3, 2]} />
        <KpiItem label="Visitors" value="4" comparisonLabel="" />
        <KpiItem label="Pageviews" value="0" comparisonLabel="" sparkline={[0, 0, 0]} />
      </KpiStrip>,
    )
    const [visits, visitors, views] = screen.getAllByRole('button')
    // Only the sparkline's row, and only from 1280 (xl) — reserved in every tile, drawn or not, so a
    // tile without a sparkline keeps the row's value baseline (it dropped 24 px before).
    for (const tile of [visits, visitors, views])
      expect(tile?.querySelector('.min-h-5')?.className).toMatch(/(^| )hidden xl:flex( |$)/)
    expect(container.querySelectorAll('svg polyline')).toHaveLength(1)
  })

  it('a loading tile keeps the delta row only when a comparison is coming', () => {
    wrap(
      <KpiStrip>
        <KpiItem label="Visits" value="" comparisonLabel="Nov 1 – Nov 30" loading />
        <KpiItem label="Visitors" value="" comparisonLabel="" loading />
      </KpiStrip>,
    )
    const [compared, plain] = screen.getAllByRole('button')
    expect(compared?.querySelector('.min-h-5')?.className).toMatch(/(^| )flex( |$)/)
    // Without a comparison only the reserved sparkline row from 1280, never at phone widths.
    expect(plain?.querySelector('.min-h-5')?.className).toMatch(/(^| )hidden xl:flex( |$)/)
  })

  it('a long label takes two lines, the value stays at the foot of the label block', () => {
    // "Besucher mit Fehlern" was "Besucher mit Feh…" in a 390 px half tile.
    wrap(
      <KpiStrip>
        <KpiItem label="Besucher mit Fehlern" value="35" comparisonLabel="x" />
        <KpiItem label="Fehler" value="204" comparisonLabel="x" />
      </KpiStrip>,
    )
    const label = screen.getByText('Besucher mit Fehlern')
    expect(label).toHaveClass('line-clamp-2')
    expect(label).not.toHaveClass('truncate')
    // mt-auto: in a row whose other label wraps, the value moves down to the shared baseline.
    expect(screen.getByText('204').parentElement).toHaveClass('mt-auto')
  })

  it('delta shows arrow + sign and good/bad color, "–" when not comparable', () => {
    const bad = computeDelta({
      current: 0.44,
      previous: 0.41,
      unit: 'percent',
      goodDirection: 'down',
    })
    const { container, rerender } = wrap(<Delta delta={bad} comparisonLabel="last month" />)
    const el = container.querySelector('[role="img"]') as HTMLElement
    expect(el).toHaveTextContent('+3 pp')
    expect(el).toHaveClass('text-danger')
    expect(el.querySelector('svg')).not.toBeNull()
    rerender(
      <TooltipProvider>
        <Delta
          delta={{ kind: 'none', reason: 'low-coverage', message: 'Not enough data' }}
          comparisonLabel="x"
        />
      </TooltipProvider>,
    )
    expect(container.querySelector('[role="img"]')).toHaveTextContent('–')
  })
})

describe('SegmentedControl and FilterChip', () => {
  it('segmented control is a radiogroup; arrows change the selection', async () => {
    const onChange = vi.fn()
    wrap(
      <SegmentedControl
        label="Range"
        value="7d"
        onValueChange={onChange}
        options={[
          { value: '7d', label: '7 days' },
          { value: '30d', label: '30 days' },
        ]}
      />,
    )
    expect(screen.getByRole('radiogroup', { name: 'Range' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: '7 days' })).toBeChecked()
    await userEvent.click(screen.getByRole('radio', { name: '30 days' }))
    expect(onChange).toHaveBeenCalledWith('30d')
  })

  it('chip removes with × or Backspace and names the filter', async () => {
    const onRemove = vi.fn()
    wrap(
      <FilterChip
        dimension="Country"
        operator="is"
        values="Germany or Austria"
        onEdit={() => {}}
        onRemove={onRemove}
      />,
    )
    await userEvent.click(
      screen.getByRole('button', { name: 'Remove filter Country is Germany or Austria' }),
    )
    const body = screen.getByRole('button', {
      name: 'Country is Germany or Austria, edit filter',
    })
    // Label in Name: the visible text is the start of the name.
    expect(body).toHaveTextContent(/^Country is Germany or Austria$/)
    body.focus()
    await userEvent.keyboard('{Backspace}')
    expect(onRemove).toHaveBeenCalledTimes(2)
  })
})

describe('CodeBlock', () => {
  it('wraps at spaces, never inside a token like </script> (ui-review bug 4)', () => {
    const code = '<script defer src="https://example.com/adnek.js" data-site="2"></script>'
    render(
      <TooltipProvider>
        <CodeBlock code={code} />
      </TooltipProvider>,
    )
    const token = screen.getByText('data-site="2"></script>')
    const pre = token.closest('pre') as HTMLElement
    expect(pre.textContent).toBe(code)
    expect(pre.className).toContain('whitespace-pre-wrap')
    expect(pre.className).not.toContain('break-all')
    // m4: a token is one inline-block, so "data-site" never breaks at its hyphen.
    expect(token.className).toContain('inline-block')
  })

  it('unwrapped (stack traces): the scroll region leaves a column for Copy', () => {
    render(
      <TooltipProvider>
        <CodeBlock code={'Error: x\n    at f (a.js:1:1)'} wrap={false} scrollLabel="Stack trace" />
      </TooltipProvider>,
    )
    const region = screen.getByRole('region', { name: 'Stack trace' })
    expect(region.className).toContain('mr-[calc(var(--control-h-sm)+1rem)]')
    expect(region.contains(screen.getByRole('button', { name: 'Copy code' }))).toBe(false)
  })

  it('says so when the browser blocks the clipboard, instead of nothing', async () => {
    const user = userEvent.setup()
    const blocked = vi
      .spyOn(navigator.clipboard, 'writeText')
      .mockRejectedValue(new Error('denied'))
    render(
      <TooltipProvider>
        <CodeBlock code="TXT record" />
        <Toaster />
      </TooltipProvider>,
    )
    await user.click(screen.getByRole('button', { name: 'Copy code' }))
    expect(await screen.findByText("Couldn't copy value")).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Copy code' })).toBeInTheDocument()
    blocked.mockRestore()
  })
})

describe('paletteFilter (m7)', () => {
  const items = [
    { label: 'Goals' },
    { label: 'New goal' },
    { label: 'Organization › General' },
    { label: 'Audit log' },
  ]
  it('drops fuzzy hits once a prefix or word match exists', () => {
    const f = paletteFilter(items, 'goal')
    expect(items.map((i) => f([i.label]) > 0)).toEqual([true, true, false, false])
  })
  it('keeps fuzzy hits when nothing matches better', () => {
    expect(paletteFilter(items, 'adt')(['Audit log'])).toBeGreaterThan(0)
  })
})

describe('Select', () => {
  it('styles an option label, in the trigger too (release numbers in monospace)', () => {
    wrap(
      <Select
        aria-label="Release"
        value="2026.12.2"
        onValueChange={() => {}}
        options={[
          { value: 'any', label: 'All releases' },
          { value: '2026.12.2', label: '2026.12.2', className: 'font-mono' },
        ]}
      />,
    )
    const trigger = screen.getByRole('combobox', { name: 'Release' })
    expect(within(trigger).getByText('2026.12.2')).toHaveClass('font-mono')
  })
})

/**
 * The date picker at 390 px: presets are one row that scrolls sideways (they took three rows and
 * pushed Apply under the tab bar) and a popover on phones ends above the fixed tab bar. jsdom has
 * no layout; this pins the classes the browser check relied on.
 */
describe('Date picker on a phone', () => {
  it('keeps the presets on one scrolling row and the popover above the tab bar', () => {
    const today = '2026-12-14'
    render(
      <Popover open>
        <PopoverContent aria-label="Range">
          <RangePanel
            value={{ from: '2026-11-15', to: today }}
            today={today}
            timeZone="UTC"
            presets={presets(today)}
            onPreset={() => {}}
            onApply={() => {}}
            onCancel={() => {}}
          />
        </PopoverContent>
      </Popover>,
    )
    const row = screen.getByRole('button', { name: 'Today' }).closest('ul') as HTMLElement
    expect(row.className).toContain('overflow-x-auto')
    expect(row.className).not.toMatch(/(^| )flex-wrap( |$)/)
    expect(row.querySelector('li')).toHaveClass('shrink-0')
    expect(screen.getByRole('dialog', { name: 'Range' }).className).toContain(
      'max-md:max-h-[calc(var(--radix-popover-content-available-height)-3.125rem',
    )
  })
})

function AlwaysMountedDialog() {
  const [open, setOpen] = useState(false)
  return (
    <>
      <button type="button" onClick={() => setOpen(true)}>
        Open
      </button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent aria-describedby={undefined}>
          <DialogTitle>Title</DialogTitle>
        </DialogContent>
      </Dialog>
    </>
  )
}

describe('Dialog', () => {
  it('returns focus to the control that opened an always-mounted dialog', async () => {
    const user = userEvent.setup()
    const elsewhere = document.createElement('button')
    document.body.append(elsewhere)
    elsewhere.focus()
    render(<AlwaysMountedDialog />)
    await user.click(screen.getByRole('button', { name: 'Open' }))
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    await user.keyboard('{Escape}')
    expect(screen.getByRole('button', { name: 'Open' })).toHaveFocus()
    elsewhere.remove()
  })
})

describe('Field', () => {
  it('describes the control only by elements that are shown, after its own description', () => {
    render(
      <>
        <p id="own">Own hint</p>
        <Field label="Name" helper="Shown when valid" error="Required">
          <Input aria-describedby="own" />
        </Field>
      </>,
    )
    const input = screen.getByRole('textbox', { name: 'Name' })
    const ids = (input.getAttribute('aria-describedby') ?? '').split(' ')
    expect(ids[0]).toBe('own')
    for (const id of ids) expect(document.getElementById(id)).not.toBeNull()
    expect(input).toHaveAccessibleDescription('Own hint Required')
  })
})

describe('toast', () => {
  it('keeps an error when later toasts fill the stack', () => {
    render(<Toaster />)
    act(() => {
      toast({ title: 'Delete failed', tone: 'error' })
      toast({ title: 'Saved 1' })
      toast({ title: 'Saved 2' })
      toast({ title: 'Saved 3' })
    })
    expect(screen.getByText('Delete failed')).toBeInTheDocument()
    expect(screen.queryByText('Saved 1')).toBeNull()
    expect(screen.getByText('Saved 3')).toBeInTheDocument()
  })
})
