import { initExt } from './ext'

try {
  initExt()
} catch {
  // never break the host page
}
