import { t } from '@/lib/i18n'
// WebAuthn glue: the server (go-webauthn) sends options with base64url strings and expects the
// credential back as JSON with base64url fields. Written out instead of
// PublicKeyCredential.parse*OptionsFromJSON / toJSON so older Safari and Firefox work too.

export function b64uToBytes(s: string): Uint8Array<ArrayBuffer> {
  const b = atob(
    s
      .replace(/-/g, '+')
      .replace(/_/g, '/')
      .padEnd(Math.ceil(s.length / 4) * 4, '='),
  )
  return Uint8Array.from(b, (c) => c.charCodeAt(0))
}

export function bytesToB64u(buf: ArrayBuffer | ArrayBufferView): string {
  const bytes =
    buf instanceof ArrayBuffer
      ? new Uint8Array(buf)
      : new Uint8Array(buf.buffer, buf.byteOffset, buf.byteLength)
  let s = ''
  for (const b of bytes) s += String.fromCharCode(b)
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

type Json = Record<string, unknown>
type Desc = { id: string; type: 'public-key'; transports?: AuthenticatorTransport[] }
const descs = (list: unknown) =>
  (list as Desc[] | undefined)?.map((c) => ({ ...c, id: b64uToBytes(c.id) }))

export const passkeysSupported = () =>
  typeof window !== 'undefined' && typeof window.PublicKeyCredential === 'function'

/** navigator.credentials.get with server options; returns the assertion as JSON for the API. */
export async function getPasskey(options: unknown, signal?: AbortSignal): Promise<Json> {
  const pk = (options as { publicKey: Json }).publicKey
  const cred = (await navigator.credentials.get({
    publicKey: {
      ...(pk as unknown as PublicKeyCredentialRequestOptions),
      challenge: b64uToBytes(pk.challenge as string),
      allowCredentials: descs(pk.allowCredentials),
    },
    signal,
  })) as PublicKeyCredential | null
  if (!cred) throw new DOMException(t('No passkey selected'), 'NotAllowedError')
  const r = cred.response as AuthenticatorAssertionResponse
  return {
    id: cred.id,
    rawId: bytesToB64u(cred.rawId),
    type: cred.type,
    authenticatorAttachment: cred.authenticatorAttachment ?? undefined,
    clientExtensionResults: cred.getClientExtensionResults(),
    response: {
      clientDataJSON: bytesToB64u(r.clientDataJSON),
      authenticatorData: bytesToB64u(r.authenticatorData),
      signature: bytesToB64u(r.signature),
      userHandle: r.userHandle ? bytesToB64u(r.userHandle) : undefined,
    },
  }
}

/** navigator.credentials.create with server options; returns the attestation as JSON. */
export async function createPasskey(options: unknown): Promise<Json> {
  const pk = (options as { publicKey: Json }).publicKey
  const user = pk.user as Json
  const cred = (await navigator.credentials.create({
    publicKey: {
      ...(pk as unknown as PublicKeyCredentialCreationOptions),
      challenge: b64uToBytes(pk.challenge as string),
      user: {
        ...(user as unknown as PublicKeyCredentialUserEntity),
        id: b64uToBytes(user.id as string),
      },
      excludeCredentials: descs(pk.excludeCredentials),
    },
  })) as PublicKeyCredential | null
  if (!cred) throw new DOMException(t('No passkey created'), 'NotAllowedError')
  const r = cred.response as AuthenticatorAttestationResponse
  return {
    id: cred.id,
    rawId: bytesToB64u(cred.rawId),
    type: cred.type,
    authenticatorAttachment: cred.authenticatorAttachment ?? undefined,
    clientExtensionResults: cred.getClientExtensionResults(),
    response: {
      clientDataJSON: bytesToB64u(r.clientDataJSON),
      attestationObject: bytesToB64u(r.attestationObject),
      transports: r.getTransports?.() ?? [],
    },
  }
}

/** A cancelled or timed-out browser prompt (not an error worth a red message). */
export const isPasskeyCancel = (e: unknown) =>
  e instanceof DOMException && (e.name === 'NotAllowedError' || e.name === 'AbortError')
