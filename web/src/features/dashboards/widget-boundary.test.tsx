import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { RootError } from '@/routes/__root'
import { WidgetBoundary } from './widget-view'

afterEach(() => vi.restoreAllMocks())

const boom = { fail: true }
function Boom() {
  if (boom.fail) throw new TypeError("Cannot read properties of null (reading '0')")
  return <p>Map</p>
}

// ui-review blocker: a map widget showed "Cannot read properties of null (reading '0')".
describe('error boundaries never show exception text', () => {
  it('widget: a sentence and Try again; details go to the console only', async () => {
    const log = vi.spyOn(console, 'error').mockImplementation(() => {})
    boom.fail = true
    render(
      <WidgetBoundary>
        <Boom />
      </WidgetBoundary>,
    )
    expect(screen.getByText("This widget couldn't load")).toBeInTheDocument()
    expect(screen.queryByText(/Cannot read properties/)).toBeNull()
    expect(log).toHaveBeenCalled()
    boom.fail = false
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(screen.getByText('Map')).toBeInTheDocument()
  })

  it('page: a sentence and Try again', async () => {
    const log = vi.spyOn(console, 'error').mockImplementation(() => {})
    const reset = vi.fn()
    render(<RootError error={new Error('secret stack detail')} reset={reset} />)
    expect(screen.getByRole('main')).toBeInTheDocument()
    expect(screen.getByText("This page couldn't load")).toBeInTheDocument()
    expect(screen.queryByText(/secret stack detail/)).toBeNull()
    expect(log).toHaveBeenCalled()
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(reset).toHaveBeenCalled()
  })
})
