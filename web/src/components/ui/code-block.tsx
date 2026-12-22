import { Check, Copy } from 'lucide-react'
import { useCopy } from '@/lib/clipboard'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { IconButton } from './button'

/** Icon button that copies `value`: a check and "Copied" for 2 s (announced); a blocked clipboard toasts. */
export function CopyButton({
  value,
  label,
  className,
}: {
  value: string
  label: string
  className?: string
}) {
  const { copied, copy } = useCopy()
  return (
    <>
      <IconButton
        label={copied ? t('Copied') : label}
        size="icon-sm"
        className={className}
        onClick={() => void copy(value)}
      >
        {copied ? <Check aria-hidden="true" /> : <Copy aria-hidden="true" />}
      </IconButton>
      <span aria-live="polite" className="sr-only">
        {copied ? t('Copied to clipboard') : ''}
      </span>
    </>
  )
}

/** §6 Code block: Geist Mono 13/20 on --subtle with a Copy button ("Copied" for 2 s, announced). */
export function CodeBlock({
  code,
  label = t('Copy code'),
  className,
  scrollLabel,
  wrap = true,
  id,
  expanded = false,
}: {
  code: string
  label?: string
  className?: string
  /** Long text (stack traces): the block scrolls from 24rem and is one tab stop with this name. */
  scrollLabel?: string
  /**
   * false: lines keep their breaks and scroll sideways inside the block only (stack traces, where a wrapped
   * frame reads as a new one); the page itself never scrolls sideways.
   */
  wrap?: boolean
  /** The scroll region's id (aria-controls of a "Show all" toggle next to the block). */
  id?: string
  /** With scrollLabel: no 24rem limit, the block shows every line. */
  expanded?: boolean
}) {
  // By default wraps instead of scrolling sideways (nothing scrolls horizontally, navigation.md §9.2),
  // at spaces only: each token is an inline-block, so "data-site" never breaks at its hyphen;
  // a token breaks only when it alone is wider than the block (m4). A wrapped line continues with a
  // hanging indent (its own indent + 4ch), so a stack frame or a long call never looks like a new line.
  const pre = !wrap ? (
    <pre className="w-max min-w-full p-3 font-mono text-callout leading-5 whitespace-pre text-fg">
      <code>{code}</code>
    </pre>
  ) : (
    <pre className="p-3 pr-[calc(var(--control-h-sm)+1.25rem)] font-mono text-callout leading-5 whitespace-pre-wrap text-fg">
      <code>
        {code.split('\n').map((line, l) => {
          const hang = `${(line.match(/^\s*/)?.[0].length ?? 0) + 4}ch`
          return (
            <span
              // biome-ignore lint/suspicious/noArrayIndexKey: lines of a static string.
              key={l}
              className="block min-h-5"
              style={{ paddingLeft: hang, textIndent: `-${hang}` }}
            >
              {line.split(/(\s+)/).map((item, i) =>
                /^\s*$/.test(item) ? (
                  item
                ) : (
                  <span
                    // biome-ignore lint/suspicious/noArrayIndexKey: tokens of a static string.
                    key={i}
                    className="inline-block max-w-full indent-0 [overflow-wrap:anywhere]"
                  >
                    {item}
                  </span>
                ),
              )}
            </span>
          )
        })}
      </code>
    </pre>
  )
  return (
    <div className={cn('relative rounded-md bg-subtle', className)}>
      {scrollLabel ? (
        <section
          aria-label={scrollLabel}
          // biome-ignore lint/a11y/noNoninteractiveTabindex: a scrolling region must be reachable by keyboard.
          tabIndex={0}
          id={id}
          className={cn(
            'rounded-md',
            wrap ? 'overflow-y-auto' : 'overflow-auto',
            // Unwrapped lines are wider than the block: Copy gets its own column, never over the code.
            !wrap && 'mr-[calc(var(--control-h-sm)+1rem)]',
            !expanded && 'max-h-96',
          )}
        >
          {pre}
        </section>
      ) : (
        pre
      )}
      <CopyButton value={code} label={label} className="absolute top-2 right-2" />
    </div>
  )
}
