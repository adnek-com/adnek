import { fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { cleanEntries, ListEditor, splitEntries } from './list-editor'

const ipError = (v: string) =>
  /^[\d.:/a-f]+$/i.test(v) ? undefined : 'Enter an IP address or a range like 10.0.0.0/8.'

function setup(values: string[] = ['10.0.0.1'], onSave = vi.fn()) {
  render(
    <TooltipProvider>
      <ListEditor
        open
        onOpenChange={() => {}}
        title="Edit excluded IP addresses"
        entryLabel="IP address"
        values={values}
        max={100}
        validate={ipError}
        onSave={onSave}
      />
    </TooltipProvider>,
  )
  return { onSave, user: userEvent.setup() }
}

describe('ListEditor (settings.md §5.4)', () => {
  it('splits pasted lines and merges duplicates', () => {
    expect(splitEntries(' a\r\nb,, c ;\n')).toEqual(['a', 'b', 'c'])
    expect(cleanEntries(['a', ' a ', '', 'b'])).toEqual(['a', 'b'])
  })

  it('paste splits lines into rows; the counter counts unique entries', async () => {
    const { onSave, user } = setup()
    expect(screen.getByText('1 of 100')).toBeInTheDocument()
    const first = screen.getByRole('textbox', { name: 'IP address 1' })
    fireEvent.paste(first, {
      clipboardData: { getData: () => '192.168.0.1\n10.0.0.1\n172.16.0.0/12' },
    })
    expect(screen.getAllByRole('textbox')).toHaveLength(4)
    expect(screen.getByRole('textbox', { name: 'IP address 4' })).toHaveValue('172.16.0.0/12')
    expect(screen.getByText('3 of 100')).toBeInTheDocument()
    expect(screen.getByText(/Duplicate: merged/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(onSave).toHaveBeenCalledWith(['10.0.0.1', '192.168.0.1', '172.16.0.0/12'])
  })

  it('validates each entry inline and focuses the first invalid one', async () => {
    const { onSave, user } = setup([])
    const input = screen.getByRole('textbox', { name: 'IP address 1' })
    await user.type(input, 'not an ip')
    await user.click(screen.getByRole('button', { name: 'Add row' }))
    expect(screen.getByRole('textbox', { name: 'IP address 2' })).toHaveFocus()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(onSave).not.toHaveBeenCalled()
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(input).toHaveAccessibleDescription(/Enter an IP address/)
    expect(input).toHaveFocus()
  })

  it('asks inline before discarding changes', async () => {
    const { user } = setup()
    await user.click(screen.getByRole('button', { name: 'Remove 10.0.0.1' }))
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.getByText('Discard your changes?')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Keep editing' })).toHaveFocus()
  })
})
