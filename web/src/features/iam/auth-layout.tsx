import type * as React from 'react'
import { useEffect, useRef } from 'react'
import { Logo } from '@/components/layout/app-shell'
import { Card } from '@/components/ui/card'
import { usePageTitle } from '@/lib/page-title'
import { cn } from '@/lib/utils'

/**
 * Centered single-column page for sign-in, setup, invitations and OAuth consent (no app shell).
 * The h1 takes focus when `focusKey` changes, so a step change is announced and Tab starts there.
 */
export function AuthLayout({
  title,
  subtitle,
  children,
  wide = false,
  focusKey,
  aside,
}: {
  title: string
  subtitle?: React.ReactNode
  children: React.ReactNode
  wide?: boolean
  focusKey?: unknown
  /** Content above the card (e.g. a stepper). */
  aside?: React.ReactNode
}) {
  usePageTitle(title)
  const h1 = useRef<HTMLHeadingElement>(null)
  const shown = useRef(focusKey)
  useEffect(() => {
    if (shown.current === focusKey) return
    shown.current = focusKey
    // A step that autofocused its first field keeps that focus (the field's label names it).
    const active = document.activeElement
    if (active instanceof HTMLInputElement && h1.current?.parentElement?.contains(active)) return
    // The step's own heading (h2) names the new step; the h1 is the fallback.
    const el = h1.current?.parentElement?.querySelector<HTMLElement>('h2') ?? h1.current
    if (!el) return
    el.tabIndex = -1
    el.classList.add('outline-none')
    el.focus()
  }, [focusKey])
  return (
    <div className="flex min-h-dvh flex-col">
      <main
        id="main"
        className="flex flex-1 items-start justify-center px-4 pt-[12vh] pb-16 max-sm:pt-10"
      >
        <div className={cn('w-full min-w-0', wide ? 'max-w-[560px]' : 'max-w-sm')}>
          <Logo />
          {aside && <div className="mt-6">{aside}</div>}
          <h1 ref={h1} tabIndex={-1} className="mt-6 text-title1 text-fg outline-none">
            {title}
          </h1>
          {subtitle && <div className="mt-1 text-callout text-fg-muted">{subtitle}</div>}
          <Card className="mt-6 p-(--card-p)">{children}</Card>
        </div>
      </main>
    </div>
  )
}

/** Inline monospace for commands and ids. */
export function Code({ children }: { children: React.ReactNode }) {
  return (
    <code className="rounded-xs bg-subtle px-1 py-0.5 font-mono text-caption break-all">
      {children}
    </code>
  )
}

/** Form-level error: announced, and referenced by the inputs via aria-describedby. */
export function FormError({ id, children }: { id: string; children?: React.ReactNode }) {
  if (!children) return null
  return (
    <p id={id} role="alert" className="text-callout text-danger">
      {children}
    </p>
  )
}
