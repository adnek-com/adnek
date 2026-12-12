// Minimal QR code encoder for otpauth:// URIs (ISO/IEC 18004): byte mode, error correction level M,
// versions 1–10 (up to 213 bytes). Re-implemented from the standard; no dependency. Verified with
// zxing-cpp over 113 inputs (all lengths, UTF-8).
// ponytail: versions 1–10 and level M only; longer input returns null and the UI falls back to the
// manual key. Extend the two tables for longer data.

const ECC_PER_BLOCK = [0, 10, 16, 26, 18, 24, 16, 18, 22, 22, 26]
const BLOCKS = [0, 1, 1, 1, 2, 2, 4, 4, 4, 5, 5]
const MAX_VERSION = 10

/** Array read for indexes that are in range by construction. */
const at = <T>(a: readonly T[], i: number) => a[i] as T

function rawModules(v: number): number {
  let r = (16 * v + 128) * v + 64
  if (v >= 2) {
    const n = Math.floor(v / 7) + 2
    r -= (25 * n - 10) * n - 55
    if (v >= 7) r -= 36
  }
  return r
}
const dataCodewords = (v: number) =>
  Math.floor(rawModules(v) / 8) - at(ECC_PER_BLOCK, v) * at(BLOCKS, v)

function gfMul(x: number, y: number): number {
  let z = 0
  for (let i = 7; i >= 0; i--) {
    z = (z << 1) ^ ((z >>> 7) * 0x11d)
    z ^= ((y >>> i) & 1) * x
  }
  return z & 0xff
}

function rsDivisor(degree: number): number[] {
  const r = new Array<number>(degree).fill(0)
  r[degree - 1] = 1
  let root = 1
  for (let i = 0; i < degree; i++) {
    for (let j = 0; j < degree; j++) {
      r[j] = gfMul(at(r, j), root) ^ (j + 1 < degree ? at(r, j + 1) : 0)
    }
    root = gfMul(root, 0x02)
  }
  return r
}

function rsRemainder(data: number[], divisor: number[]): number[] {
  const r = new Array<number>(divisor.length).fill(0)
  for (const b of data) {
    const factor = b ^ (r.shift() as number)
    r.push(0)
    for (let i = 0; i < r.length; i++) r[i] = at(r, i) ^ gfMul(at(divisor, i), factor)
  }
  return r
}

function alignmentPositions(v: number, size: number): number[] {
  if (v === 1) return []
  const n = Math.floor(v / 7) + 2
  const step = Math.ceil((v * 4 + 4) / (n * 2 - 2)) * 2
  const r = [6]
  for (let pos = size - 7; r.length < n; pos -= step) r.splice(1, 0, pos)
  return r
}

const MASKS: ((x: number, y: number) => boolean)[] = [
  (x, y) => (x + y) % 2 === 0,
  (_, y) => y % 2 === 0,
  (x) => x % 3 === 0,
  (x, y) => (x + y) % 3 === 0,
  (x, y) => (Math.floor(x / 3) + Math.floor(y / 2)) % 2 === 0,
  (x, y) => ((x * y) % 2) + ((x * y) % 3) === 0,
  (x, y) => (((x * y) % 2) + ((x * y) % 3)) % 2 === 0,
  (x, y) => (((x + y) % 2) + ((x * y) % 3)) % 2 === 0,
]

/** Encodes text; returns the module matrix (true = dark, [y][x]) or null if it is too long. */
export function encodeQr(text: string): boolean[][] | null {
  const bytes = new TextEncoder().encode(text)
  let v = 1
  const bitsNeeded = (ver: number) => 4 + (ver <= 9 ? 8 : 16) + bytes.length * 8
  while (v <= MAX_VERSION && bitsNeeded(v) > dataCodewords(v) * 8) v++
  if (v > MAX_VERSION) return null

  // Data bits: mode 0100, length, bytes, terminator, byte padding, pad codewords.
  const bits: number[] = []
  const put = (val: number, len: number) => {
    for (let i = len - 1; i >= 0; i--) bits.push((val >>> i) & 1)
  }
  put(4, 4)
  put(bytes.length, v <= 9 ? 8 : 16)
  for (const b of bytes) put(b, 8)
  const capacity = dataCodewords(v) * 8
  put(0, Math.min(4, capacity - bits.length))
  put(0, (8 - (bits.length % 8)) % 8)
  for (let pad = 0xec; bits.length < capacity; pad ^= 0xec ^ 0x11) put(pad, 8)
  const data: number[] = []
  for (let i = 0; i < bits.length; i += 8) {
    data.push(bits.slice(i, i + 8).reduce((a, b) => (a << 1) | b, 0))
  }

  // Split into blocks (short blocks first), add ECC, interleave.
  const nBlocks = at(BLOCKS, v)
  const ecc = at(ECC_PER_BLOCK, v)
  const raw = Math.floor(rawModules(v) / 8)
  const nShort = nBlocks - (raw % nBlocks)
  const shortLen = Math.floor(raw / nBlocks) - ecc
  const divisor = rsDivisor(ecc)
  const blocks: { d: number[]; e: number[] }[] = []
  for (let i = 0, k = 0; i < nBlocks; i++) {
    const len = shortLen + (i < nShort ? 0 : 1)
    const d = data.slice(k, k + len)
    k += len
    blocks.push({ d, e: rsRemainder(d, divisor) })
  }
  const codewords: number[] = []
  for (let i = 0; i <= shortLen; i++) {
    for (const b of blocks) if (i < b.d.length) codewords.push(at(b.d, i))
  }
  for (let i = 0; i < ecc; i++) for (const b of blocks) codewords.push(at(b.e, i))

  // Module grid, flat: index y * size + x.
  const size = v * 4 + 17
  const m = new Array<boolean>(size * size).fill(false)
  const fn = new Array<boolean>(size * size).fill(false)
  const set = (x: number, y: number, dark: boolean) => {
    m[y * size + x] = dark
    fn[y * size + x] = true
  }
  for (let i = 0; i < size; i++) {
    set(6, i, i % 2 === 0)
    set(i, 6, i % 2 === 0)
  }
  for (const [cx, cy] of [
    [3, 3],
    [size - 4, 3],
    [3, size - 4],
  ] as const) {
    for (let dy = -4; dy <= 4; dy++)
      for (let dx = -4; dx <= 4; dx++) {
        const x = cx + dx
        const y = cy + dy
        const dist = Math.max(Math.abs(dx), Math.abs(dy))
        if (x >= 0 && x < size && y >= 0 && y < size) set(x, y, dist !== 2 && dist !== 4)
      }
  }
  const al = alignmentPositions(v, size)
  const last = al.length - 1
  for (const [i, ax] of al.entries()) {
    for (const [j, ay] of al.entries()) {
      if ((i === 0 && j === 0) || (i === 0 && j === last) || (i === last && j === 0)) continue
      for (let dy = -2; dy <= 2; dy++)
        for (let dx = -2; dx <= 2; dx++)
          set(ax + dx, ay + dy, Math.max(Math.abs(dx), Math.abs(dy)) !== 1)
    }
  }
  const drawFormat = (mask: number) => {
    let rem = mask // level M = 00
    for (let i = 0; i < 10; i++) rem = (rem << 1) ^ ((rem >>> 9) * 0x537)
    const f = ((mask << 10) | rem) ^ 0x5412
    const bit = (i: number) => ((f >>> i) & 1) !== 0
    for (let i = 0; i <= 5; i++) set(8, i, bit(i))
    set(8, 7, bit(6))
    set(8, 8, bit(7))
    set(7, 8, bit(8))
    for (let i = 9; i < 15; i++) set(14 - i, 8, bit(i))
    for (let i = 0; i < 8; i++) set(size - 1 - i, 8, bit(i))
    for (let i = 8; i < 15; i++) set(8, size - 15 + i, bit(i))
    set(8, size - 8, true)
  }
  drawFormat(0)
  if (v >= 7) {
    let rem = v
    for (let i = 0; i < 12; i++) rem = (rem << 1) ^ ((rem >>> 11) * 0x1f25)
    const f = (v << 12) | rem
    for (let i = 0; i < 18; i++) {
      const dark = ((f >>> i) & 1) !== 0
      const a = size - 11 + (i % 3)
      const b = Math.floor(i / 3)
      set(a, b, dark)
      set(b, a, dark)
    }
  }

  // Codewords in the zigzag order, two columns at a time from the right, skipping column 6.
  let i = 0
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5
    for (let vert = 0; vert < size; vert++)
      for (let j = 0; j < 2; j++) {
        const x = right - j
        const y = ((right + 1) & 2) === 0 ? size - 1 - vert : vert
        if (!fn[y * size + x] && i < codewords.length * 8) {
          m[y * size + x] = ((at(codewords, i >>> 3) >>> (7 - (i & 7))) & 1) !== 0
          i++
        }
      }
  }

  const applyMask = (k: number) => {
    const mask = at(MASKS, k)
    for (let y = 0; y < size; y++)
      for (let x = 0; x < size; x++)
        if (!fn[y * size + x] && mask(x, y)) m[y * size + x] = !m[y * size + x]
  }
  const rows = () => Array.from({ length: size }, (_, y) => m.slice(y * size, (y + 1) * size))
  let best = 0
  let bestScore = Number.POSITIVE_INFINITY
  for (let k = 0; k < 8; k++) {
    applyMask(k)
    drawFormat(k)
    const score = penalty(rows())
    if (score < bestScore) {
      best = k
      bestScore = score
    }
    applyMask(k)
  }
  applyMask(best)
  drawFormat(best)
  return rows()
}

const FINDER = [1, 0, 1, 1, 1, 0, 1, 0, 0, 0, 0]
const FINDER_REV = [...FINDER].reverse()

/** N3: finder-like 1:1:3:1:1 runs next to 4 light modules, in a line padded with the quiet zone. */
function finderLike(line: boolean[]): number {
  const p = [0, 0, 0, 0, ...line.map(Number), 0, 0, 0, 0]
  let n = 0
  for (let i = 0; i + 11 <= p.length; i++) {
    if (FINDER.every((b, j) => p[i + j] === b) || FINDER_REV.every((b, j) => p[i + j] === b)) n++
  }
  return n * 40
}

/** Mask penalty: runs of 5+ (N1), 2×2 blocks (N2), finder-like patterns (N3), balance (N4). */
function penalty(m: boolean[][]): number {
  const size = m.length
  const g = (y: number, x: number) => at(at(m, y), x)
  let score = 0
  let dark = 0
  for (let a = 0; a < size; a++) {
    score += finderLike(at(m, a)) + finderLike(m.map((r) => at(r, a)))
    let rowRun = 1
    let colRun = 1
    for (let b = 0; b < size; b++) {
      if (g(a, b)) dark++
      if (b > 0) {
        rowRun = g(a, b) === g(a, b - 1) ? rowRun + 1 : 1
        colRun = g(b, a) === g(b - 1, a) ? colRun + 1 : 1
        if (rowRun === 5) score += 3
        else if (rowRun > 5) score++
        if (colRun === 5) score += 3
        else if (colRun > 5) score++
      }
      if (a > 0 && b > 0) {
        const c = g(a, b)
        if (c === g(a - 1, b) && c === g(a, b - 1) && c === g(a - 1, b - 1)) score += 3
      }
    }
  }
  const total = size * size
  score += (Math.ceil(Math.abs(dark * 20 - total * 10) / total) - 1) * 10
  return score
}

/** SVG path of the dark modules with a 4-module quiet zone; viewBox = 0 0 size+8 size+8. */
export function qrPath(m: boolean[][]): { d: string; size: number } {
  let d = ''
  m.forEach((row, y) => {
    row.forEach((dark, x) => {
      if (dark) d += `M${x + 4} ${y + 4}h1v1h-1z`
    })
  })
  return { d, size: m.length + 8 }
}
