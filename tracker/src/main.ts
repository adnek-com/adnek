import { init } from './tracker'

try {
  init()
} catch {
  // never break the host page
}
