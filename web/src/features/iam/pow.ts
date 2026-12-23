// Proof of work for password sign-in under attack (428 pow_required): find a counter so that SHA-256 of
// "challenge:counter" starts with `bits` zero bits. Runs in a Web Worker so the form stays responsive.

const BATCH = 512
const enc = new TextEncoder()

function zeroBits(b: Uint8Array): number {
  let n = 0
  for (const x of b) {
    if (x) return n + Math.clz32(x) - 24
    n += 8
  }
  return n
}

/** The pow string answering challenge (hashcash with crypto.subtle; batches keep the digests in flight). */
export async function solve(challenge: string, bits: number): Promise<string> {
  for (let base = 0; ; base += BATCH) {
    const tries = Array.from({ length: BATCH }, (_, i) => `${challenge}:${base + i}`)
    const sums = await Promise.all(tries.map((s) => crypto.subtle.digest('SHA-256', enc.encode(s))))
    const hit = sums.findIndex((d) => zeroBits(new Uint8Array(d)) >= bits)
    if (hit >= 0) return `${challenge}:${base + hit}`
  }
}

/** solve in a worker; inline where workers are unavailable (tests). */
export function solveInWorker(challenge: string, bits: number): Promise<string> {
  if (typeof Worker === 'undefined') return solve(challenge, bits)
  return new Promise((resolve, reject) => {
    const w = new Worker(new URL('./pow.worker.ts', import.meta.url), { type: 'module' })
    w.onmessage = (e: MessageEvent<string>) => {
      w.terminate()
      resolve(e.data)
    }
    w.onerror = (e) => {
      w.terminate()
      reject(new Error(e.message))
    }
    w.postMessage({ challenge, bits })
  })
}
