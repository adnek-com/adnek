// @adnek/errors: framework error handlers that send exceptions to adnek through the snippet's window.adnek (also set
// by @adnek/tracker's init()), or through a capture function you pass in.

/** Prop values; each is sent as a string of at most 256 characters, at most 30 props per exception. */
export type Props = Record<string, string | number | boolean | null | undefined>

export interface CaptureOptions {
  /** false for an error your code did not handle (shown as unhandled); default true. */
  handled?: boolean
  /** Context such as the area of the app, sent like event props (never personal data). */
  props?: Props
}

/** The signature of captureException; @adnek/tracker's captureException fits. */
export type Capture = (error: unknown, options?: CaptureOptions) => void

/**
 * Sends a caught error to adnek: adnek('exception', error, options). Does nothing on the server, without the snippet
 * or the tracker, or when the snippet lacks data-errors="true" (init({ errors: true }) for @adnek/tracker).
 */
export const captureException: Capture = (error, options) => {
  if (typeof window !== 'undefined')
    (window as unknown as { adnek?: (...a: unknown[]) => void }).adnek?.(
      'exception',
      error,
      options,
    )
}
