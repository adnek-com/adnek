import { Check, Copy } from 'lucide-react'
import type * as React from 'react'
import { useEffect, useId, useRef, useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { copyText } from '@/lib/clipboard'
import { t } from '@/lib/i18n'

/**
 * settings.md §5.5 show-once secret: the step that replaces the create form inside the same dialog.
 * Read-only mono field + Copy ("✓ Copied" for 2 s, announced), a warning, a usage line, and only
 * Done. Esc or Done before any copy turn the footer into "Close without copying? · Keep open ·
 * Close". The secret lives only in this component's props: it is never stored or shown again.
 *
 * The caller's `<Dialog>` must ignore `onOpenChange(false)` while this step is shown (and hide the
 * ✕): the step closes itself through `onDone`.
 */
export function ShowOnce({
  secret,
  title = t('Token created'),
  description,
  what = 'token',
  warning,
  usage,
  extra,
  step,
  stepCount,
  onDone,
}: {
  secret: string
  title?: string
  /** What it can do: "“Claude Desktop” can read statistics for Localhost until 9 Mar 2027." */
  description?: React.ReactNode
  /** "token", "invite link" … (lower case; used in sentences). */
  what?: string
  warning?: React.ReactNode
  /** "Use it as Authorization: Bearer adk_… or paste it into your MCP client." */
  usage?: React.ReactNode
  /** Blocks after the usage line, e.g. client configuration snippets. */
  extra?: React.ReactNode
  step?: number
  stepCount?: number
  onDone: () => void
}) {
  const id = useId()
  const [copied, setCopied] = useState(false)
  const [everCopied, setEverCopied] = useState(false)
  const [prompt, setPrompt] = useState(false)
  const done = useRef<HTMLButtonElement>(null)
  const wasPrompt = useRef(false)
  const What = what.charAt(0).toUpperCase() + what.slice(1)

  useEffect(() => {
    if (!copied) return
    const item = setTimeout(() => setCopied(false), 2000)
    return () => clearTimeout(item)
  }, [copied])
  useEffect(() => {
    if (wasPrompt.current && !prompt) done.current?.focus()
    wasPrompt.current = prompt
  }, [prompt])
  const latest = useRef({ everCopied, prompt, onDone })
  latest.current = { everCopied, prompt, onDone }
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      const s = latest.current
      if (s.everCopied) s.onDone()
      else setPrompt(!s.prompt)
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [])

  async function copy() {
    try {
      if (!navigator.clipboard) throw new Error('unavailable')
      await navigator.clipboard.writeText(secret)
      setCopied(true)
      setEverCopied(true)
      setPrompt(false)
    } catch {
      // Says why and how to copy manually (the field selects all on click).
      void copyText(secret, What)
    }
  }

  return (
    <>
      <DialogHeader step={step} stepCount={stepCount}>
        <DialogTitle>{title}</DialogTitle>
        {description && <DialogDescription>{description}</DialogDescription>}
      </DialogHeader>
      <div className="flex items-start gap-2 rounded-md border border-border-input bg-subtle py-1.5 pr-1.5 pl-3">
        <code
          id={`${id}-secret`}
          className="min-w-0 flex-1 py-1 font-mono text-[13px] break-all text-fg select-all"
        >
          {secret}
        </code>
        <Button size="sm" autoFocus onClick={() => void copy()} aria-describedby={`${id}-secret`}>
          {copied ? <Check aria-hidden="true" /> : <Copy aria-hidden="true" />}
          {copied ? t('Copied') : t('Copy')}
        </Button>
      </div>
      <p aria-live="polite" className="sr-only">
        {copied ? t('{What} copied to the clipboard', { What }) : ''}
      </p>
      <Banner tone="warning">
        {warning ??
          t(
            'This is the only time the {what} is shown. Store it in your password manager or the app now.',
            { what },
          )}
      </Banner>
      {usage && <p className="text-callout text-fg-muted">{usage}</p>}
      {extra}
      <DialogFooter>
        {prompt ? (
          <>
            <p id={`${id}-prompt`} className="mr-auto text-callout text-fg">
              {t('Close without copying? You can’t see this {what} again.', { what })}
            </p>
            <Button autoFocus aria-describedby={`${id}-prompt`} onClick={() => setPrompt(false)}>
              {t('Keep open')}
            </Button>
            <Button variant="danger" onClick={onDone}>
              {t('Close')}
            </Button>
          </>
        ) : (
          <Button
            ref={done}
            variant="primary"
            onClick={() => (everCopied ? onDone() : setPrompt(true))}
          >
            {t('Done')}
          </Button>
        )}
      </DialogFooter>
    </>
  )
}
