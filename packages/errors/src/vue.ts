// Vue 3 and Nuxt: a plugin that reports errors reaching app.config.errorHandler, then hands them to the handler that
// was set before (or logs them, as Vue does without one). Typed structurally: no import of vue.
import { type Capture, captureException } from './index.js'

export { type Capture, type CaptureOptions, captureException } from './index.js'

type ErrorHandler = (err: unknown, instance: unknown, info: string) => unknown

/** The part of a Vue app the plugin uses. */
export interface VueApp {
  config: { errorHandler?: ErrorHandler | null | undefined }
}

/** app.use(AdnekVue) or app.use(AdnekVue, { capture }); install it after other plugins that set errorHandler. */
export const AdnekVue = {
  install(app: VueApp, options: { capture?: Capture } = {}): void {
    const prev = app.config.errorHandler
    app.config.errorHandler = (err, instance, info) => {
      ;(options.capture ?? captureException)(err, { handled: false })
      if (prev) prev(err, instance, info)
      else console.error(err)
    }
  },
}
