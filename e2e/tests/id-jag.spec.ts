import { generateKeyPairSync, randomUUID, sign } from 'node:crypto'
import { expect, test } from '@playwright/test'
import { apiLogin, call, createUser, mcpTool, orgId, run } from '../lib/helpers'
import { admin, baseURL, external, idpPort, sql } from '../lib/stack'

// Enterprise-Managed Authorization (ID-JAG) against the stub OIDC identity provider of the compose stack
// (e2e/idp/idp.mjs, http://idp:8080 for adnek): the owner trusts the IdP for identity assertion grants in Settings ›
// Single sign-on (an hour-old sign-in: "Confirm it's you" first); a confidential client (private_key_jwt) exchanges an
// ID-JAG for a member at the token endpoint and calls /mcp; the REST API refuses the token; the exchange counts as the
// member's SSO sign-in.

const issuer = 'http://idp:8080' // as adnek sees the IdP on the compose network
const idp = `http://localhost:${idpPort}` // as the test reaches it
const b64 = (v: unknown) => Buffer.from(JSON.stringify(v)).toString('base64url')
/** sql() through psql: every org in scope (row-level security), the last statement's output. */
const sqlAll = (statement: string) => sql(`SET adnek.org_id = '*'; ${statement}`).split('\n').at(-1) ?? ''

test('ID-JAG: the owner trusts the IdP, a client exchanges an ID-JAG with private_key_jwt and calls /mcp', async ({
  page,
  playwright,
}) => {
  test.skip(external, 'needs the stub identity provider and database access (compose mode only)')
  await apiLogin(page)
  const org = await orgId(page)
  const policy = await call(page, 'GET', `/api/v1/orgs/${org}/policies`)
  await call(page, 'PUT', `/api/v1/orgs/${org}/policies`, {
    ...policy,
    mcp_enabled: true,
    mcp_scope_ceiling: [...new Set([...policy.mcp_scope_ceiling, 'stats:read'])],
  })
  const http = await playwright.request.newContext() // no session cookies: tokens only
  const email = `ivy-${run}@e2e.adnek.test`
  const ivy = await playwright.request.newContext()
  await createUser(page, ivy, email, 'ivy uses a long passphrase 2026')
  await ivy.dispose()

  // The owner turns ID-JAG on. Their sign-in is an hour old, so saving asks to confirm it first (step-up).
  sql(`UPDATE sessions SET auth_time = now() - interval '1 hour'
       WHERE revoked_at IS NULL AND user_id = (SELECT id FROM users WHERE email = '${admin.email}')`)
  await page.goto('/settings/sso')
  await page.getByLabel('Issuer URL', { exact: true }).fill(issuer)
  await page.getByLabel('Client ID', { exact: true }).fill('adnek-e2e')
  await page.getByLabel('Client secret', { exact: true }).fill('e2e client secret')
  await page.getByRole('switch', { name: 'Allow sign-in with single sign-on' }).check()
  await page.getByRole('switch', { name: 'Accept identity assertion grants (ID-JAG)' }).check()
  await page.getByRole('button', { name: /Save changes/ }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toHaveAccessibleName('Confirm it’s you')
  await dialog.getByLabel('Password').fill(admin.password)
  await dialog.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByText('Changes saved', { exact: true })).toBeVisible()
  const sso = await call(page, 'GET', `/api/v1/orgs/${org}/sso`)
  expect(sso.connection.id_jag_enabled).toBe(true)
  expect(sso.id_jag_audience).toBe(baseURL)

  try {
    // Ivy's IdP identity is linked, as her first SSO sign-in would have done, 10 days ago (past the 7 days an org that
    // requires SSO allows tokens).
    const subject = `ivy-${run}`
    sqlAll(`INSERT INTO user_identities (connection_id, subject, user_id, last_login_at)
            SELECT c.id, '${subject}', u.id, now() - interval '10 days' FROM sso_connections c, users u
            WHERE c.org_id = ${org} AND u.email = '${email}'`)

    // The client: a client metadata document with its public key (private_key_jwt). adnek fetches documents only from
    // public https hosts, so the test seeds its cache of the document instead.
    const client = `https://assistant.e2e.adnek.test/${run}.json`
    const { privateKey, publicKey } = generateKeyPairSync('ec', { namedCurve: 'P-256' })
    const meta = {
      client_id: client,
      client_name: `Enterprise assistant ${run}`,
      redirect_uris: ['https://assistant.e2e.adnek.test/cb'],
      token_endpoint_auth_method: 'private_key_jwt',
      jwks: { keys: [{ ...publicKey.export({ format: 'jwk' }), kid: 'c1', alg: 'ES256', use: 'sig' }] },
    }
    sqlAll(`INSERT INTO oauth_clients
              (client_id, registration, name, redirect_uris, metadata, metadata_expires_at, auth_method)
            VALUES ('${client}', 'cimd', '${meta.client_name}', ARRAY['https://assistant.e2e.adnek.test/cb'],
                    '${JSON.stringify(meta)}', now() + interval '1 hour', 'private_key_jwt')`)
    const clientAssertion = () => {
      const now = Math.floor(Date.now() / 1000)
      const claims = { iss: client, sub: client, aud: baseURL, iat: now, exp: now + 120, jti: randomUUID() }
      const input = `${b64({ alg: 'ES256', kid: 'c1', typ: 'JWT' })}.${b64(claims)}`
      const sig = sign('sha256', Buffer.from(input), { key: privateKey, dsaEncoding: 'ieee-p1363' })
      return `${input}.${sig.toString('base64url')}`
    }
    // The IdP's token exchange, stubbed: it signs an ID-JAG for Ivy's subject, this client and adnek's MCP resource.
    const idJag = async (claims: Record<string, unknown> = {}) => {
      const res = await http.post(`${idp}/id-jag`, {
        data: {
          sub: subject,
          aud: baseURL,
          client_id: client,
          resource: `${baseURL}/mcp`,
          scope: 'stats:read',
          ...claims,
        },
      })
      return (await res.json()).id_jag as string
    }
    const exchange = async (assertion: string) =>
      http.post(`${baseURL}/oauth/token`, {
        form: {
          grant_type: 'urn:ietf:params:oauth:grant-type:jwt-bearer',
          assertion,
          client_id: client,
          client_assertion_type: 'urn:ietf:params:oauth:client-assertion-type:jwt-bearer',
          client_assertion: clientAssertion(),
        },
      })

    // A subject no member is linked to: invalid_grant.
    const unknown = await exchange(await idJag({ sub: `stranger-${run}` }))
    expect(unknown.status()).toBe(400)
    expect((await unknown.json()).error).toBe('invalid_grant')

    const res = await exchange(await idJag())
    expect(res.status(), await res.text()).toBe(200)
    const token = await res.json()
    expect(token.token_type).toBe('Bearer')
    expect(token.scope).toBe('stats:read')
    expect(token.refresh_token).toBeUndefined()
    const listed = await mcpTool(http, token.access_token, 'list_sites', {})
    expect(Array.isArray(listed.sites)).toBe(true)
    // MCP only: the REST API refuses the token.
    const rest = await http.get(`${baseURL}/api/v1/me`, { headers: { Authorization: `Bearer ${token.access_token}` } })
    expect(rest.status()).toBe(401)
    // The exchange counts as Ivy's SSO sign-in to the org.
    expect(
      sqlAll(`SELECT last_login_at > now() - interval '5 minutes' FROM user_identities WHERE subject = '${subject}'`),
    ).toBe('t')
  } finally {
    await call(page, 'DELETE', `/api/v1/orgs/${org}/sso`) // also unlinks the identities
    await http.dispose()
  }
})
