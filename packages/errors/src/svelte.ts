// SvelteKit: a handleError hook for src/hooks.client.ts that reports unexpected errors (not 404s). Typed
// structurally: no import of @sveltejs/kit. Server errors (hooks.server.ts) go to a backend integration.
import { type Capture, captureException } from './index.js'

export { type Capture, type CaptureOptions, captureException } from './index.js'

/** The part of SvelteKit's handleError input the hook uses. */
export interface HandleErrorInput {
  error: unknown
  status?: number
}

/**
 * export const handleError = adnekHandleError() in hooks.client.ts; handler is your own handleError, called after
 * the report (its return value, e.g. an App.Error, is returned).
 */
export function adnekHandleError<I extends HandleErrorInput = HandleErrorInput, R = void>(
  options: { capture?: Capture; handler?: (input: I) => R } = {},
): (input: I) => R | undefined {
  return (input) => {
    if (input.status !== 404) (options.capture ?? captureException)(input.error, { handled: false })
    return options.handler?.(input)
  }
}
