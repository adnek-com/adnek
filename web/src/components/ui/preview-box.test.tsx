import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { PreviewBox } from './preview-box'

describe('PreviewBox (WEBB-12)', () => {
  it('names a failed preview and retries, even while the figure is still unknown', async () => {
    const retry = vi.fn()
    render(
      <PreviewBox title="Would have matched" counting error onRetry={retry} below={<i>chart</i>}>
        12 visits
      </PreviewBox>,
    )
    expect(screen.getByText('The preview couldn’t load.')).toBeInTheDocument()
    expect(screen.queryByText('Counting…')).not.toBeInTheDocument()
    expect(screen.queryByText('chart')).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(retry).toHaveBeenCalledOnce()
  })

  it('counts, then shows the figure', () => {
    const { rerender } = render(
      <PreviewBox title="t" counting error={false} onRetry={() => {}}>
        12 visits
      </PreviewBox>,
    )
    expect(screen.getByText('Counting…')).toBeInTheDocument()
    rerender(
      <PreviewBox title="t" counting={false} error={false} onRetry={() => {}}>
        12 visits
      </PreviewBox>,
    )
    expect(screen.getByText('12 visits')).toBeInTheDocument()
  })
})
