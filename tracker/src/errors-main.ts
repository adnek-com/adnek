import { initErrors } from './errors'

try {
  initErrors()
} catch {
  // never break the host page
}
