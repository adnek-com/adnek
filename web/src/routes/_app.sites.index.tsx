import { createFileRoute } from '@tanstack/react-router'
import { AllSites } from '@/features/sites/all-sites'
import { validateSiteSearch } from '@/lib/search-params'

// v3 §2.8: All sites follows the global range and compare.
export const Route = createFileRoute('/_app/sites/')({
  validateSearch: validateSiteSearch,
  component: AllSites,
})
