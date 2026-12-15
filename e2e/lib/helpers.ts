import { createHmac } from 'node:crypto'
import { type APIRequestContext, type BrowserContext, expect, type Locator, type Page } from '@playwright/test'
import { admin, baseURL, mailPort } from './stack'

export const ua =
  'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36'

/** Unique suffix per run, so external stacks can run the suite more than once. */
export const run = Date.now().toString(36)
export const day = (d: number) => new Date(Date.now() + d * 864e5).toISOString().slice(0, 10)

// ── TOTP (RFC 6238, SHA-1, 6 digits, 30 s): the server rejects a step twice, so every use waits for a new step.

function base32(s: string): Buffer {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'
  let bits = ''
  for (const c of s.replace(/[\s=]/g, '').toUpperCase()) bits += alphabet.indexOf(c).toString(2).padStart(5, '0')
  return Buffer.from(bits.match(/.{8}/g)?.map((b) => Number.parseInt(b, 2)) ?? [])
}

export function totp(secret: string, step = Math.floor(Date.now() / 30_000)): string {
  const msg = Buffer.alloc(8)
  msg.writeBigUInt64BE(BigInt(step))
  const h = createHmac('sha1', base32(secret)).update(msg).digest()
  const o = (h[h.length - 1] ?? 0) & 0xf
  return String((h.readUInt32BE(o) & 0x7fffffff) % 1_000_000).padStart(6, '0')
}

const usedSteps = new Map<string, number>()
/** A code for a step this secret has not used yet (waits up to 30 s). */
export async function freshTotp(secret: string): Promise<string> {
  for (;;) {
    const step = Math.floor(Date.now() / 30_000)
    // Avoid the last 2 s of a step: the code could expire between typing and the server check.
    if (step > (usedSteps.get(secret) ?? -1) && Date.now() % 30_000 < 28_000) {
      usedSteps.set(secret, step)
      return totp(secret, step)
    }
    await new Promise((r) => setTimeout(r, 500))
  }
}

// ── API ──────────────────────────────────────────────────────────────────────────────────────────

type Req = APIRequestContext | BrowserContext | Page
const req = (r: Req): APIRequestContext => ('request' in r ? r.request : r)

/** JSON call that must succeed; returns the parsed body (undefined for 204). */
export async function call<T = any>(
  r: Req,
  method: string,
  path: string,
  data?: unknown,
  headers: Record<string, string> = {},
): Promise<T> {
  const res = await req(r).fetch(`${baseURL}${path}`, { method, data, headers })
  expect(res.ok(), `${method} ${path} → ${res.status()} ${await res.text()}`).toBeTruthy()
  return (res.status() === 204 ? undefined : await res.json()) as T
}

/** Password sign-in through the API into the context's cookie jar (users without a second factor). */
export async function apiLogin(r: Req, email = admin.email, password = admin.password) {
  const body = await call(r, 'POST', '/api/v1/auth/login', { email, password })
  expect(body.status, 'password-only account').toBe('authenticated')
}

export const me = (r: Req) => call(r, 'GET', '/api/v1/me')
export async function orgId(r: Req): Promise<number> {
  return (await me(r)).orgs[0].id
}

/** Creates a site through the API; returns its id. */
export async function createSite(r: Req, name: string, domain: string): Promise<number> {
  const s = await call(r, 'POST', '/api/v1/sites', { name, domain, timezone: 'UTC', currency: 'EUR' })
  return s.id
}

/** A personal token of the signed-in user (session, within the step-up window). */
export async function createPat(r: Req, org: number, scopes = ['stats:read'], name = `e2e ${run}`) {
  const t = await call(r, 'POST', '/api/v1/me/tokens', { org_id: org, name, scopes, expires_in_days: 30 })
  return t.token as string
}

/** Calls an MCP tool on /mcp with token and returns its structured result (a tool error fails the test). */
export async function mcpTool(r: APIRequestContext, token: string, name: string, args: unknown) {
  const res = await r.post(`${baseURL}/mcp`, {
    headers: {
      Authorization: `Bearer ${token}`,
      Accept: 'application/json, text/event-stream',
      'Content-Type': 'application/json',
      'MCP-Protocol-Version': '2025-06-18',
    },
    data: { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name, arguments: args } },
  })
  const text = await res.text()
  expect(res.status(), text).toBe(200)
  const json = text.trimStart().startsWith('{') ? text : (text.match(/^data: (.*)$/m)?.[1] ?? '')
  const result = JSON.parse(json).result
  expect(result.isError, JSON.stringify(result.content)).toBeFalsy()
  return result.structuredContent
}

/**
 * One raw JSON-RPC request on /mcp; returns the JSON-RPC response (`result` or `error`). With `tasks` it is sent in the
 * 2026-07-28 form that declares the MCP Tasks extension in the request's client capabilities (`_meta`).
 */
export async function mcpRpc(
  r: APIRequestContext,
  token: string,
  method: string,
  params: Record<string, unknown> = {},
  opts: { tasks?: boolean } = {},
): Promise<{ result?: any; error?: { code: number; message: string } }> {
  const headers: Record<string, string> = {
    Authorization: `Bearer ${token}`,
    Accept: 'application/json, text/event-stream',
    'Content-Type': 'application/json',
    'MCP-Protocol-Version': '2025-06-18',
  }
  let p = params
  if (opts.tasks) {
    headers['MCP-Protocol-Version'] = '2026-07-28'
    headers['Mcp-Method'] = method
    if (typeof params.name === 'string') headers['Mcp-Name'] = params.name
    p = {
      ...params,
      _meta: {
        'io.modelcontextprotocol/protocolVersion': '2026-07-28',
        'io.modelcontextprotocol/clientCapabilities': { extensions: { 'io.modelcontextprotocol/tasks': {} } },
      },
    }
  }
  const res = await r.post(`${baseURL}/mcp`, { headers, data: { jsonrpc: '2.0', id: 1, method, params: p } })
  const text = await res.text()
  let msg: { result?: any; error?: { code: number; message: string } } = {}
  try {
    msg = JSON.parse(text.trimStart().startsWith('{') ? text : (text.match(/^data: (.*)$/m)?.[1] ?? '{}'))
  } catch {}
  // A JSON-RPC error may come with an HTTP error status (2026-07-28); anything else must be 200.
  if (!msg.error) expect(res.status(), `${method}: ${text}`).toBe(200)
  return msg
}

/**
 * The plain text of the newest email to `to` (that contains `text`, if given) in the stack's mail sink (Mailpit,
 * compose.e2e.yml), waiting up to 15 s for it to arrive.
 */
export async function mailTo(r: Req, to: string, text?: string): Promise<string> {
  const api = `http://localhost:${mailPort}/api/v1`
  let id = ''
  await expect
    .poll(
      async () => {
        const res = await req(r).get(`${api}/search`, { params: { query: `to:"${to}"${text ? ` "${text}"` : ''}` } })
        id = res.ok() ? ((await res.json()).messages?.[0]?.ID ?? '') : ''
        return id
      },
      { message: `an email to ${to}`, timeout: 15_000 },
    )
    .not.toBe('')
  return (await (await req(r).get(`${api}/message/${id}`)).json()).Text as string
}

/** The invitation link in the newest email to `to` (mailTo). */
export async function mailedInvite(r: Req, to: string): Promise<string> {
  const url = (await mailTo(r, to)).match(/https?:\/\/\S+\/invite\?token=\S+/)?.[0]
  expect(url, `an invitation link in the email to ${to}`).toBeTruthy()
  return url as string
}

/**
 * Invites `email`; returns the invite URL: shown to the inviter without SMTP, else read from the email in the mail
 * sink. `r` is signed in as someone with members:manage.
 */
export async function invite(r: Req, org: number, email: string, role: string, siteGrants?: unknown[]) {
  const inv = await call(r, 'POST', `/api/v1/orgs/${org}/invitations`, { email, role, site_grants: siteGrants })
  return (inv.invite_url as string | undefined) || mailedInvite(r, email)
}

/** Creates a password user in the admin's org through an accepted invitation (signs `user` in). */
export async function createUser(adminReq: Req, user: Req, email: string, password: string, role = 'analyst') {
  const url = await invite(adminReq, await orgId(adminReq), email, role)
  const token = new URL(url).searchParams.get('token')
  await call(user, 'POST', `/api/v1/invitations/${token}/accept`, { name: email.split('@')[0], password })
}

/** POST /api/v1/query with a bearer token; rows as objects keyed by column id. */
export async function query(r: APIRequestContext, token: string, body: Record<string, unknown>) {
  const res = await r.post(`${baseURL}/api/v1/query`, {
    headers: { Authorization: `Bearer ${token}` },
    data: { from: day(-1), to: day(1), ...body },
  })
  expect(res.status(), await res.text()).toBe(200)
  const { columns, rows } = await res.json()
  return (rows as unknown[][]).map((row) =>
    Object.fromEntries((columns as { id: string }[]).map((c, i) => [c.id, row[i]])),
  ) as Record<string, any>[]
}

/** Sends tracker events as a browser would (non-bot user agent). */
export async function track(r: APIRequestContext, events: Record<string, unknown> | Record<string, unknown>[]) {
  const res = await r.post(`${baseURL}/api/event`, { data: events, headers: { 'User-Agent': ua } })
  expect(res.status(), await res.text()).toBe(202)
}

// ── Browser ──────────────────────────────────────────────────────────────────────────────────────

/** Collects CSP violations and uncaught page errors; assert with expect(watch.violations).toEqual([]). */
export function watchPage(page: Page) {
  const violations: string[] = []
  const errors: string[] = []
  page.on('console', (m) => {
    const t = m.text()
    if (/Content Security Policy|Refused to (load|execute|apply|connect|frame)/i.test(t)) violations.push(t)
  })
  page.on('pageerror', (e) => errors.push(e.message))
  return { violations, errors }
}

/** Whether a mouse click at the element's center would hit the element (nothing covers it). */
export const isOnTop = (l: Locator) =>
  l.evaluate((el) => {
    const r = el.getBoundingClientRect()
    const hit = document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2)
    return !!hit && el.contains(hit)
  })

/**
 * Picks an option of a Radix Select with the keyboard. Inside dialogs the listbox renders under the dialog
 * overlay, so a mouse click cannot reach it (defect, asserted on its own in ui.spec.ts).
 */
export async function pickOption(page: Page, trigger: Locator, option: string) {
  await trigger.click()
  const opt = page.getByRole('option', { name: option, exact: true })
  await opt.focus()
  await page.keyboard.press('Enter')
  await expect(trigger).toHaveText(option)
}

/** Signs in through the login form (password step). */
export async function uiLogin(page: Page, email: string, password: string) {
  await page.goto('/login')
  await page.getByLabel('Email').fill(email)
  await page.getByLabel('Password', { exact: true }).fill(password)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
}
