import { useCallback, useRef, useState, type ReactNode } from 'react'
import { ActionSheet, btn, btnGhost, input, type ApiError } from './ui'
import { passkeysSupported, stepUpWithPasskey } from './passkey'

// Reusable step-up confirmation for dangerous admin actions (cash-out
// review, contract resolve, referral release, fee/maintenance changes,
// master role change, custom-badge delete, group delete).
//
// Backend contract: those endpoints require step-up credentials in the
// JSON body — `password` for accounts without 2FA, `totpCode` (a fresh
// authenticator code) for accounts with 2FA. A missing/wrong credential
// answers 403 { stepUpRequired: true, totpRequired: boolean }.
//
// Usage: wrap the request, spreading the credentials into the body, and
// render the sheet next to the component's other markup:
//
//   const { withStepUp, stepUpSheet } = useStepUp()
//   await withStepUp('update platform fees', (creds) =>
//     api('/api/admin/fees', { method: 'PUT',
//       body: JSON.stringify({ ...feeForm, ...creds }) }))
//   ...
//   {stepUpSheet}
//
// The first attempt sends no credentials. On a 403 step-up response the
// bottom sheet opens (password + authenticator-code fields; the one the
// server asked for is required) and Confirm retries the same request
// with the entered credentials. A wrong credential keeps the sheet open
// with the server's message so the admin can re-enter; any other error
// closes the sheet and propagates. Cancelling rejects with
// StepUpCancelledError — check isStepUpCancelled(e) in catch blocks so
// a deliberate cancel is not toasted as an error.
//
// Callers with an idempotency key must generate it once, outside the
// request closure, so the retry reuses the same key.

export type StepUpCredentials = { password?: string; totpCode?: string }

export class StepUpCancelledError extends Error {
  constructor() {
    super('Step-up confirmation cancelled')
    this.name = 'StepUpCancelledError'
  }
}

export function isStepUpCancelled(e: unknown): boolean {
  return e instanceof StepUpCancelledError ||
    (e instanceof Error && e.name === 'StepUpCancelledError')
}

function isStepUpError(e: unknown): e is ApiError {
  const err = e as ApiError | null
  return !!err && err.status === 403 && err.stepUpRequired === true
}

type Pending<T> = {
  request: (creds: StepUpCredentials) => Promise<T>
  resolve: (value: T) => void
  reject: (reason: unknown) => void
}

export function useStepUp(): {
  withStepUp: <T>(
    actionLabel: string,
    request: (creds: StepUpCredentials) => Promise<T>,
  ) => Promise<T>
  stepUpSheet: ReactNode
} {
  const [sheet, setSheet] = useState<{ actionLabel: string; totpRequired: boolean } | null>(null)
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  // The in-flight request waiting on the sheet. Only one at a time:
  // the sheet is modal, so a second action cannot start meanwhile.
  const pending = useRef<Pending<unknown> | null>(null)

  const close = useCallback(() => {
    pending.current = null
    setSheet(null)
    setPassword('')
    setCode('')
    setError('')
    setBusy(false)
  }, [])

  const withStepUp = useCallback(async <T,>(
    actionLabel: string,
    request: (creds: StepUpCredentials) => Promise<T>,
  ): Promise<T> => {
    try {
      return await request({})
    } catch (e) {
      if (!isStepUpError(e)) throw e
      // A sheet is already open for another action; don't clobber its
      // pending request (the caller treats this as a silent cancel).
      if (pending.current) throw new StepUpCancelledError()
      setPassword('')
      setCode('')
      setError('')
      setSheet({ actionLabel, totpRequired: e.totpRequired === true })
      return new Promise<T>((resolve, reject) => {
        pending.current = {
          request: request as (creds: StepUpCredentials) => Promise<unknown>,
          resolve: resolve as (value: unknown) => void,
          reject,
        }
      })
    }
  }, [])

  const cancel = useCallback(() => {
    if (busy) return
    const p = pending.current
    close()
    p?.reject(new StepUpCancelledError())
  }, [busy, close])

  const ready = sheet !== null &&
    (sheet.totpRequired ? code.length === 6 : password.length > 0)

  const submit = async () => {
    const p = pending.current
    if (!p || !sheet || busy || !ready) return
    setBusy(true)
    setError('')
    try {
      const result = await p.request({
        ...(password ? { password } : {}),
        ...(code ? { totpCode: code } : {}),
      })
      close()
      p.resolve(result)
    } catch (e) {
      if (isStepUpError(e)) {
        // Wrong password/code: stay open for another try. The code is
        // single-use and time-boxed, so always clear it.
        setSheet({ ...sheet, totpRequired: e.totpRequired === true })
        setCode('')
        setError(e.message || 'That confirmation was not accepted — try again.')
        setBusy(false)
      } else {
        close()
        p.reject(e)
      }
    }
  }

  const stepUpSheet = sheet && (
    <ActionSheet label={`Confirm it's you to ${sheet.actionLabel}`}
      title="🔐 Confirm it's you" onClose={cancel}>
      <form onSubmit={(e) => { e.preventDefault(); void submit() }}>
        <p className="break-words text-sm text-slate-500">
          This is a sensitive action. {sheet.totpRequired
            ? <>Enter a fresh 6-digit code from your authenticator app to {sheet.actionLabel}.</>
            : <>Re-enter your password to {sheet.actionLabel}.</>}
        </p>
        <div className="mt-4 space-y-3">
          <label className="block text-sm font-semibold">
            Password{sheet.totpRequired && (
              <span className="font-normal text-slate-500"> (not needed with an authenticator code)</span>
            )}
            <input type="password" autoComplete="current-password"
              aria-label={`Password to confirm: ${sheet.actionLabel}`}
              autoFocus={!sheet.totpRequired}
              value={password} onChange={(e) => setPassword(e.target.value)}
              placeholder="Your account password" className={`${input} mt-1`} />
          </label>
          <label className="block text-sm font-semibold">
            Authenticator code{!sheet.totpRequired && (
              <span className="font-normal text-slate-500"> (only if you use 2FA)</span>
            )}
            <input inputMode="numeric" autoComplete="one-time-code" maxLength={6}
              aria-label={`Authenticator code to confirm: ${sheet.actionLabel}`}
              autoFocus={sheet.totpRequired}
              value={code}
              onChange={(e) => setCode(e.target.value.replace(/\D/g, ''))}
              placeholder="6-digit code" className={`${input} mt-1 w-full max-w-64`} />
          </label>
        </div>
        {error && (
          <p role="alert" className="mt-3 break-words rounded-2xl bg-red-50 px-4 py-3 text-sm font-semibold text-red-700 dark:bg-red-950 dark:text-red-200">
            {error}
          </p>
        )}
        {passkeysSupported() && (
          <button type="button" disabled={busy}
            className="mt-4 flex min-h-11 w-full items-center justify-center gap-2 rounded-full border border-amber-600 bg-amber-50 px-4 py-2.5 font-bold text-amber-800 transition hover:bg-amber-100 active:scale-[0.98] disabled:opacity-50 dark:border-amber-500 dark:bg-amber-950 dark:text-amber-200"
            onClick={async () => {
              const p = pending.current
              if (!p || busy) return
              setBusy(true); setError('')
              try {
                await stepUpWithPasskey()
                const result = await p.request({})
                close()
                p.resolve(result)
              } catch (e) {
                if (isStepUpError(e)) {
                  setError('Passkey confirmed, but this action still needs your password or authenticator code.')
                } else {
                  setError(e instanceof Error ? e.message : 'Passkey confirmation did not work')
                }
                setBusy(false)
              }
            }}>
            <span aria-hidden="true">🔐</span> Confirm with passkey (fingerprint / face / PIN)
          </button>
        )}
        <div className="mt-4 flex flex-wrap gap-2">
          <button type="submit" className={btn} disabled={busy || !ready}>
            {busy ? 'Confirming…' : 'Confirm'}
          </button>
          <button type="button" className={btnGhost} disabled={busy} onClick={cancel}>
            Cancel
          </button>
        </div>
        <p className="mt-3 text-xs text-slate-500">
          Your password/code is sent only with this confirmation and is
          never stored.
        </p>
      </form>
    </ActionSheet>
  )

  return { withStepUp, stepUpSheet }
}
