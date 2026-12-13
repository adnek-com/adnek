import { heatmaps } from './hm'

try {
  heatmaps((document.querySelector('script[data-site]') as HTMLScriptElement | null)?.dataset || {})
} catch {
  // never break the host page
}
