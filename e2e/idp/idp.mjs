// Stub OIDC identity provider of the acceptance suite (compose.e2e.yml service "idp"): the discovery document and the
// JWKS adnek reads, and POST /id-jag, which signs the claims it is given as an ID-JAG (typ oauth-id-jag+jwt) the way an
// enterprise IdP's token exchange would. Test-only: anyone who reaches it gets an assertion signed, so it listens on
// the compose network and on loopback only. No dependencies; the key pair is new on every start.
import { generateKeyPairSync, randomUUID, sign } from 'node:crypto'
import { createServer } from 'node:http'

const issuer = process.env.ISSUER || 'http://idp:8080'
const { privateKey, publicKey } = generateKeyPairSync('rsa', { modulusLength: 2048 })
const jwk = { ...publicKey.export({ format: 'jwk' }), kid: 'e2e', alg: 'RS256', use: 'sig' }
const b64 = (v) => Buffer.from(JSON.stringify(v)).toString('base64url')

createServer((req, res) => {
  const send = (status, body) => {
    res.writeHead(status, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify(body))
  }
  if (req.method === 'GET' && req.url === '/.well-known/openid-configuration') {
    return send(200, {
      issuer,
      authorization_endpoint: `${issuer}/authorize`,
      token_endpoint: `${issuer}/token`,
      jwks_uri: `${issuer}/jwks`,
      response_types_supported: ['code'],
      subject_types_supported: ['public'],
      id_token_signing_alg_values_supported: ['RS256'],
    })
  }
  if (req.method === 'GET' && req.url === '/jwks') return send(200, { keys: [jwk] })
  if (req.method === 'POST' && req.url === '/id-jag') {
    let body = ''
    req.on('data', (c) => {
      body += c
    })
    req.on('end', () => {
      const now = Math.floor(Date.now() / 1000)
      const claims = { iss: issuer, iat: now, exp: now + 300, jti: randomUUID(), ...JSON.parse(body || '{}') }
      const input = `${b64({ alg: 'RS256', kid: 'e2e', typ: 'oauth-id-jag+jwt' })}.${b64(claims)}`
      send(200, { id_jag: `${input}.${sign('sha256', Buffer.from(input), privateKey).toString('base64url')}` })
    })
    return
  }
  send(404, { error: 'not_found' })
}).listen(8080)
