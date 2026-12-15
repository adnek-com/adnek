import { type FormEvent, useState } from 'react'
import { ShowOnce } from '@/components/settings/show-once'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code-block'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/input'
import { Select } from '@/components/ui/select'
import { t } from '@/lib/i18n'
import {
  type CreatedToken,
  errorText,
  type MeOrg,
  rotateServiceAccountClient,
  type Token,
} from './api'
import { ReauthGate } from './reauth-dialog'

// OAuth client credentials of agents (MCP extension "OAuth Client Credentials"): instead of a bearer token, a headless
// agent gets a client_id and authenticates at /oauth/token with a client secret or with private_key_jwt (its own key
// pair; adnek stores only the public keys), then uses short-lived access tokens on /mcp.

/** A JWK Set's shape as a placeholder (JSON, not prose: no translation). */
const JWKS_EXAMPLE =
  '{"keys": [{"kty": "EC", "crv": "P-256", "kid": "agent-1", "x": "…", "y": "…"}]}'

export type AgentSignIn = 'token' | 'client_secret' | 'private_key_jwt'

/** The JWK Set typed into the form: an object with a keys array, or an error to show. */
export function parseJwks(text: string): { jwks?: Record<string, unknown>; error?: string } {
  try {
    const v = JSON.parse(text)
    if (v && typeof v === 'object' && Array.isArray(v.keys) && v.keys.length > 0) return { jwks: v }
  } catch {
    // falls through
  }
  return { error: t('Paste a JWK Set with your public keys: an object with a keys list.') }
}

/** The credential choice of an agent and, for private_key_jwt, its public keys. */
export function SignInFields({
  value,
  onChange,
  jwks,
  onJwks,
  error,
  withToken = true,
}: {
  value: AgentSignIn
  onChange: (v: AgentSignIn) => void
  jwks: string
  onJwks: (v: string) => void
  error?: string
  /** Offer the bearer token (the agent wizard); rotation offers only client credentials. */
  withToken?: boolean
}) {
  const help: Record<AgentSignIn, string> = {
    token: t('A long-lived token the agent sends with every request.'),
    client_secret: t(
      'The agent gets short-lived tokens at /oauth/token with a client ID and secret (OAuth client credentials).',
    ),
    private_key_jwt: t(
      'Like a client secret, but the agent signs with its own private key; adnek stores only the public key. Recommended.',
    ),
  }
  return (
    <>
      <Field label={t('Sign-in')} helper={help[value]}>
        <Select
          value={value}
          onValueChange={(v) => onChange(v as AgentSignIn)}
          options={[
            ...(withToken ? [{ value: 'token', label: t('Token') }] : []),
            { value: 'private_key_jwt', label: t('OAuth client with a public key') },
            { value: 'client_secret', label: t('OAuth client with a secret') },
          ]}
        />
      </Field>
      {value === 'private_key_jwt' && (
        <Field
          label={t('Public keys (JWK Set)')}
          error={error}
          helper={t(
            'RSA (2048 bits or more), EC P-256/P-384 or Ed25519. Never paste a private key.',
          )}
        >
          <textarea
            value={jwks}
            onChange={(e) => onJwks(e.target.value)}
            rows={5}
            spellCheck={false}
            placeholder={JWKS_EXAMPLE}
            className="w-full rounded-md border border-border-input bg-card px-2.5 py-2 font-mono text-callout text-fg focus-visible:border-ring"
          />
        </Field>
      )}
    </>
  )
}

/** How the agent gets a token: client ID, token endpoint, resource and a request it can copy. */
function ClientDetails({ created, mcp }: { created: CreatedToken; mcp: string }) {
  const tokenUrl = `${window.location.origin}/oauth/token`
  const auth = created.client_secret
    ? `  -u "${created.client_id}:$ADNEK_CLIENT_SECRET" \\\n`
    : `  -d client_assertion_type=urn:ietf:params:oauth:client-assertion-type:jwt-bearer \\\n  -d client_assertion="$ASSERTION" \\\n`
  return (
    <div className="flex flex-col gap-3">
      <Field label={t('Client ID')}>
        <Input readOnly value={created.client_id ?? ''} className="font-mono" />
      </Field>
      <Field label={t('Token endpoint')}>
        <Input readOnly value={tokenUrl} className="font-mono" />
      </Field>
      <Field label={t('MCP URL (resource)')}>
        <Input readOnly value={mcp} className="font-mono" />
      </Field>
      {!created.client_secret && (
        <p className="text-callout text-fg-muted">
          {t(
            'The assertion is a JWT signed with your private key: iss and sub = client ID, aud = {issuer}, a unique jti and an exp within the hour.',
            { issuer: window.location.origin },
          )}
        </p>
      )}
      <CodeBlock
        code={`curl ${tokenUrl} \\\n${auth}  -d grant_type=client_credentials \\\n  -d resource=${mcp}`}
      />
      <p className="text-callout text-fg-muted">
        {t('Tokens last 15 minutes; the agent asks for a new one when it gets 401.')}
      </p>
    </div>
  )
}

/** The result of creating or rotating an OAuth client: the secret once, or the client ID for a key pair. */
export function ClientResult({
  created,
  mcp,
  title,
  step,
  stepCount,
  onDone,
}: {
  created: CreatedToken
  mcp: string
  title: string
  step?: number
  stepCount?: number
  onDone: () => void
}) {
  if (created.client_secret)
    return (
      <ShowOnce
        title={title}
        secret={created.client_secret}
        what={t('client secret')}
        step={step}
        stepCount={stepCount}
        usage={t('Store the secret as ADNEK_CLIENT_SECRET where the agent runs.')}
        extra={<ClientDetails created={created} mcp={mcp} />}
        onDone={onDone}
      />
    )
  return (
    <div className="flex flex-col gap-5">
      <DialogHeader step={step} stepCount={stepCount}>
        <DialogTitle>{title}</DialogTitle>
        <DialogDescription>
          {t('The agent signs in with its private key; there is no secret to copy.')}
        </DialogDescription>
      </DialogHeader>
      <ClientDetails created={created} mcp={mcp} />
      <DialogFooter>
        <Button variant="primary" onClick={onDone}>
          {t('Done')}
        </Button>
      </DialogFooter>
    </div>
  )
}

/** Rotate an agent's OAuth client: a new secret, or new public keys. Tokens issued before stop working. */
export function RotateClientDialog({
  org,
  agentId,
  agentName,
  client,
  onClose,
}: {
  org: MeOrg
  agentId: number
  agentName: string
  client: Token
  onClose: (saved: boolean) => void
}) {
  const [signIn, setSignIn] = useState<AgentSignIn>(
    client.client_auth === 'client_secret' ? 'client_secret' : 'private_key_jwt',
  )
  const [jwks, setJwks] = useState('')
  const [tried, setTried] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [created, setCreated] = useState<CreatedToken>()
  const keys = signIn === 'private_key_jwt' ? parseJwks(jwks) : {}
  async function save(e: FormEvent) {
    e.preventDefault()
    setTried(true)
    if (keys.error) return
    setBusy(true)
    setError(undefined)
    try {
      setCreated(await rotateServiceAccountClient(org.id, agentId, client.id, keys.jwks))
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }
  const mcp = `${window.location.origin}${client.restrictions?.write_mode === 'read' ? '/mcp/readonly' : '/mcp'}`
  return (
    <Dialog open onOpenChange={(o) => !o && !created && onClose(false)}>
      <DialogContent size="md" hideClose={!!created}>
        <ReauthGate>
          {created ? (
            <ClientResult
              created={created}
              mcp={mcp}
              title={t('Credential rotated')}
              onDone={() => onClose(true)}
            />
          ) : (
            <form onSubmit={save} noValidate className="flex flex-col gap-5">
              <DialogHeader>
                <DialogTitle>
                  {t('Rotate the credential of {name}', { name: agentName })}
                </DialogTitle>
                <DialogDescription>
                  {t(
                    'The client ID {client} stays. Its old credential and every token issued with it stop working at once.',
                    { client: client.oauth_client_id ?? '' },
                  )}
                </DialogDescription>
              </DialogHeader>
              {error && <Banner tone="danger">{error}</Banner>}
              <SignInFields
                value={signIn}
                onChange={setSignIn}
                jwks={jwks}
                onJwks={setJwks}
                error={tried ? keys.error : undefined}
                withToken={false}
              />
              <DialogFooter>
                <Button onClick={() => onClose(false)}>{t('Cancel')}</Button>
                <Button type="submit" variant="primary" loading={busy}>
                  {t('Rotate')}
                </Button>
              </DialogFooter>
            </form>
          )}
        </ReauthGate>
      </DialogContent>
    </Dialog>
  )
}
