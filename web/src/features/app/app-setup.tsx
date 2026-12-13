import { CodeBlock } from '@/components/ui/code-block'
import { trackingOrigin } from '@/features/settings/tracking-domain'
import type { Site } from '@/lib/api/client'
import { t, tr } from '@/lib/i18n'
import { flutterSetup } from './app-model'

const code = 'font-mono'

/**
 * How to install adnek in an app (mobile-apps-ui.md §3): the Flutter package today; the native
 * packages are named as coming, without code. Used by the first-event step, the App reports' empty
 * state and Settings › Tracking.
 */
export function AppSetup({ site }: { site: Pick<Site, 'id' | 'tracking_host'> }) {
  const s = flutterSetup(site.id, trackingOrigin(site))
  return (
    <div className="flex flex-col gap-3">
      <p className="text-body text-fg-muted">
        {tr('Add the adnek package to {file} of your Flutter app:', {
          file: <code className={code}>pubspec.yaml</code>,
        })}
      </p>
      <CodeBlock code={s.pubspec} label={t('Copy dependency')} />
      <p className="text-body text-fg-muted">
        {tr('Start it in {file} before {call}. Without consent, no ID stays on the device.', {
          file: <code className={code}>main.dart</code>,
          call: <code className={code}>runApp</code>,
        })}
      </p>
      <CodeBlock code={s.main} label={t('Copy setup code')} />
      <p className="text-callout text-fg-muted">
        {t('Packages for native Android, iOS and React Native are coming soon.')}
      </p>
    </div>
  )
}
