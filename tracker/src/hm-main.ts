import { heatmaps } from './hm'
import { trackerTag } from './tracker'

try {
  heatmaps(trackerTag('hm')?.dataset || {})
} catch {
  // never break the host page
}
