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

// SHA-256 in plain JS for insecure contexts (a plain-http ADNEK_BASE_URL), where crypto.subtle is missing: without it
// the account would be locked out of password sign-in. Constants are the fractional bits of prime roots (FIPS 180-4).
const primes: number[] = []
for (let n = 2; primes.length < 64; n++) if (primes.every((p) => n % p)) primes.push(n)
const frac = (x: number) => ((x % 1) * 2 ** 32) >>> 0
const K = primes.map((p) => frac(Math.cbrt(p)))
const H0 = primes.slice(0, 8).map((p) => frac(Math.sqrt(p)))
const ror = (x: number, n: number) => (x >>> n) | (x << (32 - n))
const at = (a: ArrayLike<number>, i: number) => a[i] as number // every index below is in range
type State = [number, number, number, number, number, number, number, number]

export function sha256(m: Uint8Array): Uint8Array {
  const n = ((m.length + 72) >> 6) << 6
  const p = new Uint8Array(n)
  p.set(m)
  p[m.length] = 0x80
  const v = new DataView(p.buffer)
  v.setUint32(n - 4, m.length * 8) // the bit length; messages here are far below 512 MiB
  const H = Uint32Array.from(H0)
  const W = new Uint32Array(64) // Uint32Array keeps the sums mod 2^32
  for (let o = 0; o < n; o += 64) {
    for (let i = 0; i < 16; i++) W[i] = v.getUint32(o + i * 4)
    for (let i = 16; i < 64; i++) {
      const x = at(W, i - 15)
      const y = at(W, i - 2)
      W[i] =
        at(W, i - 16) +
        (ror(x, 7) ^ ror(x, 18) ^ (x >>> 3)) +
        at(W, i - 7) +
        (ror(y, 17) ^ ror(y, 19) ^ (y >>> 10))
    }
    let [a, b, c, d, e, f, g, h] = Array.from(H) as State
    for (let i = 0; i < 64; i++) {
      const s1 = ror(e, 6) ^ ror(e, 11) ^ ror(e, 25)
      const t1 = (h + s1 + ((e & f) ^ (~e & g)) + at(K, i) + at(W, i)) | 0
      const t2 = ((ror(a, 2) ^ ror(a, 13) ^ ror(a, 22)) + ((a & b) ^ (a & c) ^ (b & c))) | 0
      h = g
      g = f
      f = e
      e = (d + t1) | 0
      d = c
      c = b
      b = a
      a = (t1 + t2) | 0
    }
    for (const [i, x] of [a, b, c, d, e, f, g, h].entries()) H[i] = at(H, i) + x
  }
  const out = new DataView(new ArrayBuffer(32))
  for (const [i, x] of H.entries()) out.setUint32(i * 4, x)
  return new Uint8Array(out.buffer)
}

/** The pow string answering challenge (hashcash with crypto.subtle, batched to keep digests in flight; plain JS without it). */
export async function solve(challenge: string, bits: number): Promise<string> {
  const subtle = globalThis.crypto?.subtle
  for (let base = 0; ; base += BATCH) {
    const tries = Array.from({ length: BATCH }, (_, i) => enc.encode(`${challenge}:${base + i}`))
    const sums = subtle
      ? (await Promise.all(tries.map((s) => subtle.digest('SHA-256', s)))).map(
          (d) => new Uint8Array(d),
        )
      : tries.map(sha256)
    const hit = sums.findIndex((d) => zeroBits(d) >= bits)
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
