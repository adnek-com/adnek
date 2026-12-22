// The stack under test. Default: an isolated docker compose project started by global-setup.ts (fresh volumes,
// high loopback ports, torn down afterwards). With E2E_BASE_URL the suite runs against an existing adnek instead;
// checks that need the containers (server log, CLI, database, metrics port) are then skipped.
import { execFileSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'

export const external = !!process.env.E2E_BASE_URL
export const port = Number(process.env.E2E_PORT || 18580)
export const metricsPort = Number(process.env.E2E_METRICS_PORT || port + 10)
/** Stub OIDC identity provider (e2e/idp/idp.mjs) on loopback; adnek reaches it as http://idp:8080. */
export const idpPort = Number(process.env.E2E_IDP_PORT || port + 2)
/** Mail sink (Mailpit) API on loopback: every email adnek sends lands there (compose mode only). */
export const mailPort = Number(process.env.E2E_MAIL_PORT || port + 3)
export const baseURL = (process.env.E2E_BASE_URL || `http://localhost:${port}`).replace(/\/$/, '')
/** Set by global-setup.ts (unique per run unless E2E_PROJECT is given). */
export const project = () => process.env.E2E_PROJECT || 'adnek-e2e'

/** The first administrator. The wizard creates it on a fresh stack; external stacks pass their own. */
export const admin = {
  email: process.env.E2E_ADMIN_EMAIL || 'owner@e2e.adnek.test',
  password: process.env.E2E_ADMIN_PASSWORD || 'a long e2e owner passphrase 2026',
  name: 'Olive Owner',
  org: 'E2E Org',
}

const root = fileURLToPath(new URL('../..', import.meta.url))
const files = ['-f', `${root}deploy/compose/docker-compose.yml`, '-f', `${root}e2e/compose.e2e.yml`]

/** docker compose for this run's project; returns stdout. */
export function compose(args: string[], opts: { input?: string; timeout?: number } = {}): string {
  return execFileSync('docker', ['compose', '-p', project(), ...files, ...args], {
    cwd: root,
    encoding: 'utf8',
    input: opts.input,
    timeout: opts.timeout ?? 120_000,
    stdio: ['pipe', 'pipe', 'pipe'],
    env: {
      ...process.env,
      ADNEK_PORT: String(port),
      ADNEK_BASE_URL: baseURL,
      E2E_METRICS_PORT: String(metricsPort),
      E2E_IDP_PORT: String(idpPort),
      E2E_MAIL_PORT: String(mailPort),
      ADNEK_DB_PASSWORD: process.env.ADNEK_DB_PASSWORD || 'e2e',
      ADNEK_DB_READER_PASSWORD: process.env.ADNEK_DB_READER_PASSWORD || 'e2e-reader',
      ADNEK_SECRET_KEY: process.env.ADNEK_SECRET_KEY || 'unset-outside-global-setup',
      // Git Bash on Windows would rewrite /adnek into a Windows path.
      MSYS_NO_PATHCONV: '1',
    },
  })
}

/** The adnek CLI inside the container (`adnek user create`, `token create`, …). */
export const cli = (...args: string[]) => compose(['exec', '-T', 'adnek', '/adnek', ...args])

/** One SQL statement against the stack's Postgres; returns the unaligned, tuples-only result. */
export const sql = (statement: string) =>
  compose(['exec', '-T', 'postgres', 'psql', '-U', 'adnek', '-d', 'adnek', '-v', 'ON_ERROR_STOP=1', '-At', '-c', statement]).trim()

export const logs = () => compose(['logs', '--no-color', 'adnek'])
