import { Aside, FactList, FormPage, Group, Row, Value } from '@/components/settings/page'
import { Button } from '@/components/ui/button'
import { copyText } from '@/lib/clipboard'
import { t } from '@/lib/i18n'

declare const __APP_VERSION__: string | undefined
export const VERSION = typeof __APP_VERSION__ === 'string' ? __APP_VERSION__ : 'dev'
const DOCS_URL = 'https://github.com/adnek-com/adnek#readme'
const LICENSE = 'AGPL-3.0-only' // SPDX id, not translated

/** adnek › About (settings.md §7, T2): version, license, source, third-party notices, docs, endpoints; aside "Instance". */
export function AboutPane() {
  const origin = window.location.origin
  const endpoints = [
    { label: t('REST API'), url: `${origin}/api/v1` },
    { label: t('API docs'), url: `${origin}/api/docs` },
    { label: t('MCP endpoint'), url: `${origin}/mcp` },
  ]
  return (
    <FormPage
      title={t('About')}
      aside={
        <Aside title={t('Instance')}>
          <FactList
            facts={[
              { label: t('Hosting'), value: t('Self-hosted') },
              { label: t('Address'), value: window.location.host },
            ]}
          />
        </Aside>
      }
    >
      <Group title="adnek">
        <Row label={t('Version')}>
          <Value>{VERSION}</Value>
        </Row>
        <Row label={t('License')}>
          <Value>{LICENSE}</Value>
        </Row>
        {/* AGPL §13: /source redirects to ADNEK_SOURCE_URL, the source of the running (possibly modified) version. */}
        <Row label={t('Source code')}>
          <ExternalLink href="/source">{t('View source ↗')}</ExternalLink>
        </Row>
        <Row label={t('Third-party licenses')}>
          <ExternalLink href="/third-party-licenses.txt">{t('View notices ↗')}</ExternalLink>
        </Row>
        <Row label={t('Documentation')}>
          <ExternalLink href={DOCS_URL}>{t('Open docs ↗')}</ExternalLink>
        </Row>
      </Group>
      <Group title={t('Endpoints')}>
        {endpoints.map((e) => (
          <Row
            key={e.label}
            label={e.label}
            description={<span className="font-mono break-all">{e.url}</span>}
          >
            <Button variant="ghost" size="sm" onClick={() => void copyText(e.url, 'URL')}>
              {t('Copy')}
            </Button>
          </Row>
        ))}
      </Group>
    </FormPage>
  )
}

function ExternalLink({ href, children }: { href: string; children: React.ReactNode }) {
  return (
    <a
      href={href}
      target="_blank"
      rel="noopener noreferrer"
      className="hit-area text-body text-fg underline decoration-border-input underline-offset-[3px] hover:decoration-fg"
    >
      {children}
    </a>
  )
}
