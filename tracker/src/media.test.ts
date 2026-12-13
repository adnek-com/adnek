// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { media } from './media'

afterEach(() => vi.unstubAllGlobals())

beforeEach(() =>
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      observe() {}
    },
  ),
)

type Sent = [string, string, { value: number; props: Record<string, unknown> }]

it('tracks an HTML5 video: impression on play, play once, quartiles, watched time, pauses', () => {
  const now = vi.spyOn(Date, 'now').mockReturnValue(0)
  const calls: Sent[] = []
  document.body.innerHTML = `<video src="https://cdn.example/v/intro.mp4?token=abc" title="Intro"></video>
    <video data-adnek-ignore src="/skip.mp4"></video>`
  media((...a) => calls.push(a as Sent))
  const v = document.querySelector('video') as HTMLVideoElement
  let t = 0
  Object.defineProperty(v, 'currentTime', { get: () => t })
  Object.defineProperty(v, 'duration', { get: () => 100 })
  const at = (sec: number, ev = 'timeupdate', clock = sec) => {
    t = sec
    now.mockReturnValue(clock * 1000)
    v.dispatchEvent(new Event(ev))
  }
  at(0, 'play')
  for (let s = 1; s <= 60; s++) at(s)
  at(60, 'pause')
  at(60, 'play') // a resume is no new play
  at(61)
  const actions = calls.map(([, , o]) => `${o.props.action}${o.props.progress ?? ''}`)
  expect(actions).toEqual(['impression', 'play', 'progress25', 'progress50'])
  expect(calls[0][1]).toBe('https://cdn.example/v/intro.mp4')
  expect(calls[3][2]).toMatchObject({
    value: 50,
    props: { kind: 'video', title: 'Intro', length: 100 },
  })
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => true })
  dispatchEvent(new Event('visibilitychange'))
  dispatchEvent(new Event('visibilitychange')) // nothing new watched
  expect(calls.length).toBe(5)
  expect(calls[4][2]).toMatchObject({ value: 61, props: { action: 'time', pauses: 1, seeks: 0 } })
  // A jump forward is a seek, not watched time; the end completes it.
  at(95, 'seeked', 62)
  at(100, 'ended', 62)
  expect(calls.slice(5).map(([, , o]) => o.props.progress)).toEqual([75, 100])
  expect(calls[calls.length - 1][2]).toMatchObject({ value: 61, props: { seeks: 1 } })
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => false })
  now.mockRestore()
})

it('enables the YouTube API and reads its player messages', () => {
  const calls: Sent[] = []
  document.body.innerHTML = `<iframe src="https://www.youtube-nocookie.com/embed/abc123?rel=0"></iframe>`
  const f = document.querySelector('iframe') as HTMLIFrameElement
  media((...a) => calls.push(a as Sent))
  expect(new URL(f.src).searchParams.get('enablejsapi')).toBe('1')
  const msg = (data: unknown) =>
    dispatchEvent(
      new MessageEvent('message', { data: JSON.stringify(data), source: f.contentWindow }),
    )
  msg({
    event: 'infoDelivery',
    info: { playerState: 1, currentTime: 0, duration: 200, videoData: { title: 'Demo' } },
  })
  msg({ event: 'onStateChange', info: 0 })
  expect(
    calls.map(([, n, o]) => `${n} ${o.props.action}${o.props.progress ?? ''} ${o.props.title}`),
  ).toEqual([
    'https://www.youtube.com/watch?v=abc123 impression Demo',
    'https://www.youtube.com/watch?v=abc123 play Demo',
    'https://www.youtube.com/watch?v=abc123 progress25 Demo',
    'https://www.youtube.com/watch?v=abc123 progress50 Demo',
    'https://www.youtube.com/watch?v=abc123 progress75 Demo',
    'https://www.youtube.com/watch?v=abc123 progress100 Demo',
  ])
})

it('subscribes to a loaded Vimeo player on its ping answer and follows its events', () => {
  const calls: Sent[] = []
  document.body.innerHTML = `<iframe title="Tour" src="https://player.vimeo.com/video/42"></iframe>`
  const f = document.querySelector('iframe') as HTMLIFrameElement
  const posted: unknown[] = []
  vi.spyOn(f.contentWindow as Window, 'postMessage').mockImplementation((m) => posted.push(m))
  media((...a) => calls.push(a as Sent))
  expect(posted).toEqual([{ method: 'ping' }])
  const msg = (data: unknown) =>
    dispatchEvent(
      new MessageEvent('message', { data: JSON.stringify(data), source: f.contentWindow }),
    )
  msg({ method: 'ping', value: 42 })
  expect(posted).toContainEqual({ method: 'addEventListener', value: 'timeupdate' })
  msg({ event: 'play', data: { seconds: 0, duration: 60 } })
  msg({ event: 'ended', data: { seconds: 60, duration: 60 } })
  expect(calls.map(([, n, o]) => `${n} ${o.props.action}${o.props.progress ?? ''}`)).toEqual([
    'https://vimeo.com/42 impression',
    'https://vimeo.com/42 play',
    'https://vimeo.com/42 progress25',
    'https://vimeo.com/42 progress50',
    'https://vimeo.com/42 progress75',
    'https://vimeo.com/42 progress100',
  ])
})
