import { Link } from '@tanstack/react-router'
import { t } from '@/lib/i18n'

/** The one way an empty "nothing tracked yet" state points to the tracking code (EmptyState `link` slot). */
export function SetupTrackingLink() {
  return (
    <Link to="/settings/$pane" params={{ pane: 'tracking' }} className="link hit-area text-fg">
      {t('Set up tracking')}
    </Link>
  )
}
