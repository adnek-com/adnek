import { solve } from './pow'

self.onmessage = async (e: MessageEvent<{ challenge: string; bits: number }>) => {
  ;(self as unknown as Worker).postMessage(await solve(e.data.challenge, e.data.bits))
}
