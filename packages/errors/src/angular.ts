// Angular: an ErrorHandler that reports errors and logs them like Angular's default one. A plain class (no
// @Injectable, no import of @angular/core): provide it with { provide: ErrorHandler, useClass: AdnekErrorHandler },
// or useValue: new AdnekErrorHandler(capture).
import { type Capture, captureException } from './index.js'

export { type Capture, type CaptureOptions, captureException } from './index.js'

export class AdnekErrorHandler {
  constructor(private readonly capture: Capture = captureException) {}

  handleError(error: unknown): void {
    // zone.js wraps an unhandled promise rejection; its reason is the error.
    const e = (error as { rejection?: unknown } | null)?.rejection ?? error
    this.capture(e, { handled: false })
    console.error(error)
  }
}
