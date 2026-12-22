import { renderHook } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useSingleKeys } from './shortcuts'

describe('useSingleKeys', () => {
  afterEach(() => {
    document.body.replaceChildren()
  })

  it('ignores keys inside an alert dialog or an editable host', () => {
    const fn = vi.fn()
    renderHook(() => useSingleKeys({ c: fn }))
    const press = (el: HTMLElement) =>
      el.dispatchEvent(new KeyboardEvent('keydown', { key: 'c', bubbles: true }))
    for (const html of [
      '<div role="alertdialog"><button>Discard</button></div>',
      '<div contenteditable=""><span>text</span></div>',
      '<div role="combobox" tabindex="0"><span>x</span></div>',
    ]) {
      document.body.innerHTML = html
      press(document.body.querySelector('button,span') as HTMLElement)
    }
    expect(fn).not.toHaveBeenCalled()
    document.body.innerHTML = '<button>Page</button>'
    press(document.body.querySelector('button') as HTMLElement)
    expect(fn).toHaveBeenCalledTimes(1)
  })
})
