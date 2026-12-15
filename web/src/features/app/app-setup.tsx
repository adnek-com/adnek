import { useId } from 'react'
import { CodeBlock } from '@/components/ui/code-block'
import { trackingOrigin } from '@/features/settings/tracking-domain'
import type { Site } from '@/lib/api/client'
import { t, tr } from '@/lib/i18n'
import { flutterSetup } from './app-model'

const code = 'font-mono'

/** The app SDKs and their repositories (docs/tracking/mobile-apps.md › SDKs); names are not translated. */
export const SDKS = [
  { name: 'Flutter', repo: 'https://github.com/adnek-com/adnek-flutter' },
  { name: 'Android', repo: 'https://github.com/adnek-com/adnek-android' },
  { name: 'iOS', repo: 'https://github.com/adnek-com/adnek-ios' },
  { name: 'React Native', repo: 'https://github.com/adnek-com/adnek-react-native' },
]

/**
 * How to install adnek in an app (mobile-apps-ui.md §3): the Flutter setup code, then every SDK's
 * repository, whose README has the quick start. Used by the first-event step, the App reports' empty
 * state and Settings › Tracking.
 */
export function AppSetup({ site }: { site: Pick<Site, 'id' | 'tracking_host'> }) {
  const s = flutterSetup(site.id, trackingOrigin(site))
  const id = useId()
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
      <ul aria-label={t('SDKs on GitHub')} className="flex flex-col rounded-md border">
        {SDKS.map((sdk, i) => (
          <li
            key={sdk.name}
            className="flex min-h-11 items-center justify-between gap-3 border-t px-3 py-2 first:border-t-0"
          >
            <span id={`${id}-${i}`} className="text-body text-fg">
              {sdk.name}
            </span>
            <a
              href={sdk.repo}
              target="_blank"
              rel="noopener noreferrer"
              aria-describedby={`${id}-${i}`}
              className="hit-area text-callout text-fg-muted underline decoration-border-input underline-offset-3 hover:text-fg hover:decoration-fg"
            >
              {t('View on GitHub ↗')}
            </a>
          </li>
        ))}
      </ul>
    </div>
  )
}
