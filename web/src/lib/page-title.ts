import { useEffect } from 'react'
import { t } from '@/lib/i18n'

/** §5.1 window title: "<View> · <Site> – adnek" (never the app name alone). */
export function usePageTitle(view: string, site?: string): void {
  useEffect(() => {
    document.title = t('{filter} – adnek', { filter: [view, site].filter(Boolean).join(' · ') })
  }, [view, site])
}
