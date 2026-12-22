import { randomBytes } from 'node:crypto'
import { baseURL, compose, external, logs, project } from './lib/stack'

// Starts a fresh, isolated compose stack (unless E2E_BASE_URL is set) and exports the one-time setup token from
// the server log as E2E_SETUP_TOKEN for the first-run test. Workers inherit process.env.
export default async function globalSetup() {
  if (external) {
    console.log(`[e2e] using the running adnek at ${baseURL}`)
    return
  }
  process.env.E2E_PROJECT ||= `adnek-e2e-${Date.now().toString(36)}`
  process.env.ADNEK_SECRET_KEY ||= randomBytes(32).toString('base64')
  process.env.ADNEK_DB_PASSWORD ||= randomBytes(12).toString('hex')
  process.env.ADNEK_DB_READER_PASSWORD ||= randomBytes(12).toString('hex')
  console.log(`[e2e] starting compose project ${project()} on ${baseURL} (image ${process.env.E2E_IMAGE || 'adnek:dev'})`)
  // E2E_REUSE=1 (with E2E_PROJECT and E2E_KEEP=1): keep using a stack from an earlier run while writing tests.
  if (process.env.E2E_REUSE !== '1') compose(['down', '-v', '--remove-orphans'])
  // ponytail: one retry as a safety net for slow CI hosts. The first-boot race it used to cover (ClickHouse's init
  // server passing the healthcheck, then restarting) is fixed: the healthcheck queries the container hostname and
  // adnek retries connection errors on start-up migrations for ~60 s.
  for (let attempt = 1; ; attempt++) {
    try {
      compose(['up', '-d', '--wait', '--no-build'], { timeout: 300_000 })
      break
    } catch (e) {
      if (attempt >= 2) {
        console.error(logs())
        throw e
      }
      console.warn('[e2e] compose up --wait failed once, retrying')
    }
  }
  // Every start logs a new token while no user exists (the restart above included): take the last one.
  const deadline = Date.now() + 30_000
  for (;;) {
    const token = [...logs().matchAll(/\/setup\?token=([A-Za-z0-9_-]+)/g)].at(-1)?.[1]
    if (token) process.env.E2E_SETUP_TOKEN = token
    if (token || process.env.E2E_REUSE === '1') break
    if (Date.now() > deadline) throw new Error('no setup URL in the adnek log (is this a fresh stack?)')
    await new Promise((r) => setTimeout(r, 500))
  }
}
