// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest'
import { fieldName, formName, forms } from './forms'

afterEach(() => vi.unstubAllGlobals())

const stubIO = () => {
  let fire: (es: Partial<IntersectionObserverEntry>[]) => void = () => {}
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(cb: typeof fire) {
        fire = cb
      }
      observe() {}
    },
  )
  return (target: Element) => fire([{ isIntersecting: true, target }])
}

it('names fields by name, id or label and forms by attribute, id, name or position', () => {
  document.body.innerHTML = `
    <form id="signup"><input name="user[email]"><input id="zip"><label for="c">Your city *</label><input id="c" name=""></form>
    <form><input></form>`
  const [a, b] = [...document.forms]
  const [email, zip] = [...a.elements] as HTMLInputElement[]
  expect(fieldName(email)).toBe('user_email_')
  expect(fieldName(zip)).toBe('zip')
  expect(formName(a)).toBe('signup')
  expect(formName(b)).toBe('form2')
})

it('reports view, start, per-field stats without values, submit, and skips ignored fields', () => {
  const now = vi.spyOn(Date, 'now').mockReturnValue(1000)
  const calls: unknown[][] = []
  const see = stubIO()
  document.body.innerHTML = `
    <form id="f"><input name="email"><input name="pin" data-adnek-ignore><input name="name" required>
    <input type="submit"></form>`
  forms((...a) => calls.push(a))
  const f = document.forms[0]
  const [email, pin, name] = [...f.elements] as HTMLInputElement[]
  see(f)
  see(f) // one view per form and page
  email.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
  now.mockReturnValue(1400)
  email.value = 'secret@example.com'
  email.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertText' }))
  email.dispatchEvent(
    new InputEvent('input', { bubbles: true, inputType: 'deleteContentBackward' }),
  )
  now.mockReturnValue(2000)
  email.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
  pin.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
  name.dispatchEvent(new Event('invalid'))
  now.mockReturnValue(4000)
  f.dispatchEvent(new Event('submit', { bubbles: true }))
  f.dispatchEvent(new Event('submit', { bubbles: true })) // once
  expect(calls).toEqual([
    ['form', 'f', { value: 0, props: { action: 'view' } }],
    ['form', 'f', { value: 0, props: { action: 'start' } }],
    [
      'form',
      'f',
      {
        value: 3,
        props: {
          action: 'submit',
          last: 'email',
          'f.email': '1000,400,1,1,0,0',
          'f.name': '0,,0,0,1,2',
        },
      },
    ],
  ])
  expect(JSON.stringify(calls)).not.toContain('secret')
  now.mockRestore()
})

it('abandons a started form when the page is left, naming the last field', () => {
  const calls: unknown[][] = []
  stubIO()
  document.body.innerHTML = `<form name="contact"><input name="a"><textarea name="msg"></textarea></form>
    <form id="untouched"><input name="b"></form>`
  forms((...a) => calls.push(a))
  const [a, msg] = [...document.forms[0].elements] as HTMLElement[]
  a.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
  msg.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
  dispatchEvent(new Event('pagehide'))
  dispatchEvent(new Event('pagehide')) // once
  const sent = calls.map(
    (c) =>
      [c[1], (c[2] as { props: Record<string, string> }).props] as [string, Record<string, string>],
  )
  expect(sent.map(([n, p]) => `${n} ${p.action}`)).toEqual([
    'contact view',
    'contact start',
    'contact abandon',
  ])
  expect(sent[2][1].last).toBe('msg')
  expect(Object.keys(sent[2][1]).filter((k) => k.startsWith('f.'))).toEqual(['f.a', 'f.msg'])
})
