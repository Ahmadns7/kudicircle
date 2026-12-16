// Passkeys / WebAuthn browser helper.
//
// Fingerprint / face / device PIN checks happen on the user's device
// via navigator.credentials — KudiCircle only ever receives a public
// key (at registration) and signatures (at sign-in). No biometric
// data leaves the device.

import { api } from './ui'

export function passkeysSupported(): boolean {
  return typeof window !== 'undefined' &&
    'PublicKeyCredential' in window &&
    !!navigator.credentials &&
    window.isSecureContext
}

function b64urlToBuffer(s: string): ArrayBuffer {
  const pad = s.length % 4 === 0 ? '' : '='.repeat(4 - (s.length % 4))
  const raw = atob(s.replace(/-/g, '+').replace(/_/g, '/') + pad)
  const buf = new Uint8Array(raw.length)
  for (let i = 0; i < raw.length; i++) buf[i] = raw.charCodeAt(i)
  return buf.buffer
}

function bufferToB64url(buf: ArrayBuffer | null): string {
  if (!buf) return ''
  const bytes = new Uint8Array(buf)
  let raw = ''
  for (const b of bytes) raw += String.fromCharCode(b)
  return btoa(raw).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

type ServerOptions = { publicKey: Record<string, any> }

function decodeCreateOptions(pk: Record<string, any>): PublicKeyCredentialCreationOptions {
  return {
    ...pk,
    challenge: b64urlToBuffer(pk.challenge),
    user: { ...pk.user, id: b64urlToBuffer(pk.user.id) },
    excludeCredentials: (pk.excludeCredentials ?? []).map((c: any) => ({
      ...c, id: b64urlToBuffer(c.id),
    })),
  } as PublicKeyCredentialCreationOptions
}

function decodeGetOptions(pk: Record<string, any>): PublicKeyCredentialRequestOptions {
  return {
    ...pk,
    challenge: b64urlToBuffer(pk.challenge),
    allowCredentials: (pk.allowCredentials ?? []).map((c: any) => ({
      ...c, id: b64urlToBuffer(c.id),
    })),
  } as PublicKeyCredentialRequestOptions
}

function serializeCredential(cred: PublicKeyCredential): Record<string, any> {
  const r = cred.response as AuthenticatorAttestationResponse & AuthenticatorAssertionResponse
  const response: Record<string, any> = {
    clientDataJSON: bufferToB64url(r.clientDataJSON),
  }
  if (r.attestationObject) {
    response.attestationObject = bufferToB64url(r.attestationObject)
    if (typeof r.getTransports === 'function') response.transports = r.getTransports()
  }
  if (r.authenticatorData) response.authenticatorData = bufferToB64url(r.authenticatorData)
  if (r.signature) response.signature = bufferToB64url(r.signature)
  if (r.userHandle) response.userHandle = bufferToB64url(r.userHandle)
  return {
    id: cred.id,
    rawId: bufferToB64url(cred.rawId),
    type: cred.type,
    authenticatorAttachment: cred.authenticatorAttachment ?? undefined,
    clientExtensionResults: cred.getClientExtensionResults?.() ?? {},
    response,
  }
}

function friendlyError(e: unknown): Error {
  const name = (e as { name?: string })?.name
  if (name === 'NotAllowedError') {
    return new Error('Passkey cancelled or timed out — try again, or use your password.')
  }
  if (name === 'InvalidStateError') {
    return new Error('That passkey is already registered on this account.')
  }
  if (name === 'NotSupportedError') {
    return new Error('This device or browser does not support passkeys yet.')
  }
  if (name === 'SecurityError') {
    return new Error('Passkeys only work on the real KudiCircle address (https://kudicircle.qd.je).')
  }
  return e instanceof Error ? e : new Error('Passkey did not work — try again.')
}

/** Register a new passkey. Step-up credentials go to the options call. */
export async function registerPasskey(
  name: string,
  stepUp: { password?: string; totpCode?: string },
): Promise<void> {
  if (!passkeysSupported()) throw new Error('This device or browser does not support passkeys yet.')
  const opts = await api<ServerOptions>('/api/security/passkeys/register/options', {
    method: 'POST', body: JSON.stringify(stepUp),
  })
  let cred: PublicKeyCredential | null
  try {
    cred = await navigator.credentials.create({
      publicKey: decodeCreateOptions(opts.publicKey),
    }) as PublicKeyCredential | null
  } catch (e) {
    throw friendlyError(e)
  }
  if (!cred) throw new Error('Passkey setup was cancelled.')
  await api('/api/security/passkeys/register/verify', {
    method: 'POST',
    body: JSON.stringify({ name, credential: serializeCredential(cred) }),
  })
}

/** Passwordless sign-in with a discoverable passkey. Returns the user. */
export async function loginWithPasskey<T>(rememberMe: boolean): Promise<T> {
  if (!passkeysSupported()) throw new Error('This device or browser does not support passkeys yet.')
  const opts = await api<ServerOptions>('/api/auth/passkey/login/options', {
    method: 'POST', body: '{}',
  })
  let cred: PublicKeyCredential | null
  try {
    cred = await navigator.credentials.get({
      publicKey: decodeGetOptions(opts.publicKey),
    }) as PublicKeyCredential | null
  } catch (e) {
    throw friendlyError(e)
  }
  if (!cred) throw new Error('Passkey sign-in was cancelled.')
  return api<T>('/api/auth/passkey/login/verify', {
    method: 'POST',
    body: JSON.stringify({ rememberMe, credential: serializeCredential(cred) }),
  })
}

/** Confirm a sensitive action with a passkey (5-minute grant). */
export async function stepUpWithPasskey(): Promise<void> {
  if (!passkeysSupported()) throw new Error('This device or browser does not support passkeys yet.')
  const opts = await api<ServerOptions>('/api/security/passkeys/stepup/options', {
    method: 'POST', body: '{}',
  })
  let cred: PublicKeyCredential | null
  try {
    cred = await navigator.credentials.get({
      publicKey: decodeGetOptions(opts.publicKey),
    }) as PublicKeyCredential | null
  } catch (e) {
    throw friendlyError(e)
  }
  if (!cred) throw new Error('Passkey confirmation was cancelled.')
  await api('/api/security/passkeys/stepup/verify', {
    method: 'POST',
    body: JSON.stringify({ credential: serializeCredential(cred) }),
  })
}
