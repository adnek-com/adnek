import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen } from '@testing-library/react'
import type * as React from 'react'
import { describe, expect, it } from 'vitest'
import { FormPage, LongFormPage, PaneScope, PaneSection, Row, Section } from './page'

function renderInRouter(ui: React.ReactNode) {
  const root = createRootRoute({ component: () => ui })
  const router = createRouter({
    routeTree: root,
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  return render(<RouterProvider router={router} />)
}

const table = (
  <Section id="sessions" title="Sessions">
    <table>
      <caption>Sessions</caption>
      <tbody>
        <tr>
          <td>Chrome</td>
        </tr>
      </tbody>
    </table>
  </Section>
)

/**
 * design-system §5.13.2 "Column rule": in T2 and T4 nothing spans both columns. Every child —
 * tables included — renders in the form column; the grid holds only the banner row, the form
 * column and the aside / section nav.
 */
function expectColumnRule(side: 'aside' | 'nav') {
  const form = document.querySelector('[data-col="form"]')
  expect(form).not.toBeNull()
  expect(form?.contains(screen.getByRole('table', { name: 'Sessions' }))).toBe(true)
  const grid = form?.parentElement as HTMLElement
  const cols = [...grid.children].map((c) => c.getAttribute('data-col'))
  expect(cols).toEqual(['banner', 'form', side])
  expect(grid.querySelectorAll(':scope > [class*="col-span"]')).toHaveLength(0)
  expect(grid.querySelector('[data-col="banner"]')?.textContent).toBe('Warning')
}

describe('settings templates keep every section in the form column', () => {
  it('LongFormPage (T4): a table child stays in the form column, not under the nav', async () => {
    renderInRouter(
      <LongFormPage
        title="Sign-in & security"
        sections={[{ id: 'sessions', title: 'Sessions' }]}
        banner={<p>Warning</p>}
      >
        {table}
      </LongFormPage>,
    )
    await screen.findByRole('table', { name: 'Sessions' })
    expectColumnRule('nav')
  })

  it('FormPage (T2): a table child stays in the form column, not under the aside', async () => {
    renderInRouter(
      <FormPage title="General" banner={<p>Warning</p>} aside={<p>Facts</p>}>
        {table}
      </FormPage>,
    )
    await screen.findByRole('table', { name: 'Sessions' })
    expectColumnRule('aside')
  })

  it('offers no full-width slot in a two-column template', () => {
    const sections = [{ id: 'a', title: 'A' }]
    const t4 = (
      // @ts-expect-error T4 has no `wide` slot: a full-width table needs the T3 CollectionPage.
      <LongFormPage title="x" sections={sections} wide={table}>
        {null}
      </LongFormPage>
    )
    const t2 = (
      // @ts-expect-error T2 has no `wide` slot either.
      <FormPage title="x" wide={table}>
        {null}
      </FormPage>
    )
    expect(t4 && t2).toBeTruthy()
  })
})

/**
 * §5.13.2 rows on phones (< 48rem container): the row wraps, the text keeps 11rem, a control that
 * doesn't fit drops below at full width; selects and text inputs always do. jsdom has no container
 * queries, so this pins the class contract the browser check (390 px) relies on.
 */
describe('Row on narrow containers', () => {
  it('wraps the row and stacks selects and text inputs at full width', () => {
    render(
      <>
        <Row label="Keep data for" description="Older data is deleted daily.">
          <select aria-label="Months">
            <option>25 months</option>
          </select>
        </Row>
        <Row label="Password">
          <button type="button">Change…</button>
        </Row>
        <Row label="Theme" stacked>
          <p>tiles</p>
        </Row>
      </>,
    )
    const control = screen.getByRole('combobox', { name: 'Months' }).parentElement as HTMLElement
    const row = control.parentElement as HTMLElement
    expect(row.className).toContain('@max-[48rem]/page:flex-wrap')
    expect((row.firstElementChild as HTMLElement).className).toContain('@max-[48rem]/page:basis-44')
    // Full row width once wrapped, always for form fields.
    expect(control.className).toContain('@max-[48rem]/page:grow')
    expect(control.className).toMatch(/@max-\[48rem\]\/page:has-\[select,textarea,.*\]:basis-full/)
    // A small button stays inline (only grows if it wraps); wide containers keep the D17 column.
    const button = screen.getByRole('button', { name: 'Change…' }).parentElement as HTMLElement
    expect(button.className).toContain('@min-[48rem]/page:min-w-[min(var(--set-control),50%)]')
    // `stacked` rows are already one column.
    expect(screen.getByText('tiles').parentElement?.className).not.toContain('flex-wrap')
  })
})

/**
 * A site pane's head on a phone (390 px): the site name gives way, the page name stays whole and
 * the section tabs keep one line that scrolls sideways. jsdom has no layout; this pins the classes.
 */
describe('site pane head on a phone', () => {
  it('truncates the site, keeps the page name and scrolls the tabs', async () => {
    const labels = ['Tracking & snippets', 'Keys', 'Setup checklist', 'Custom dimensions']
    renderInRouter(
      <PaneScope.Provider value="A very long website name that never fits">
        <PaneSection.Provider
          value={{
            title: 'Tracking',
            tabs: labels.map((label, i) => ({ id: `t${i}`, label, current: i === 3 })),
          }}
        >
          <FormPage title="Custom dimensions">
            <p>Body</p>
          </FormPage>
        </PaneSection.Provider>
      </PaneScope.Provider>,
    )
    const h1 = await screen.findByRole('heading', { level: 1, name: 'Tracking' })
    expect(h1.parentElement?.className).toContain('shrink-0')
    const site = screen.getByRole('link', { name: 'A very long website name that never fits' })
    expect(site.className).toContain('truncate')
    expect(site.parentElement?.className).toContain('shrink-[999]')
    const tabs = screen.getByRole('navigation', { name: 'Tracking' })
    expect(tabs.className).toContain('overflow-x-auto')
    expect(tabs.className).not.toContain('flex-wrap')
    expect(screen.getByRole('link', { name: 'Custom dimensions' })).toHaveAttribute(
      'aria-current',
      'page',
    )
  })
})
