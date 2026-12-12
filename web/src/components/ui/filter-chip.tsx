import { Tag, X } from 'lucide-react'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'

/**
 * §6 FilterChip: the body edits (opens the caller's popover), × removes; Backspace/Delete on the
 * focused body removes too. min-height --chip-h; on coarse pointers 32 px visual + transparent
 * padding = 44 px target, × target 44 × 44.
 */
export function FilterChip({
  dimension,
  operator,
  values,
  onEdit,
  onRemove,
  segment = false,
  className,
}: {
  dimension: string
  operator: string
  values: string
  onEdit?: () => void
  onRemove: () => void
  /** Segment chip: tag icon and selected fill. */
  segment?: boolean
  className?: string
}) {
  const label = segment ? `Segment ${values}` : `${dimension} ${operator} ${values}`
  return (
    <span
      className={cn(
        'inline-flex min-h-(--chip-h) max-w-full items-center pointer-coarse:py-1.5',
        className,
      )}
    >
      <span
        className={cn(
          'inline-flex h-full min-h-(--chip-h) max-w-full items-center rounded-full border border-border-input text-callout pointer-coarse:min-h-8',
          segment ? 'bg-selected' : 'bg-card',
        )}
      >
        <button
          type="button"
          onClick={onEdit}
          onKeyDown={(e) => {
            if (e.key === 'Backspace' || e.key === 'Delete') {
              e.preventDefault()
              onRemove()
            }
          }}
          // WCAG 2.5.3 Label in Name: the name starts with the visible text.
          aria-label={onEdit ? t('{label}, edit filter', { label }) : label}
          className="hit-area flex min-w-0 items-center gap-1 self-stretch rounded-l-full pr-1 pl-2.5 hover:bg-muted focus-visible:-outline-offset-2"
        >
          {segment && (
            <Tag aria-hidden="true" className="size-3.5 shrink-0 fill-current text-fg-muted" />
          )}
          {/* Spaces between the parts so the visible text reads "Country is Germany" (Label in Name). */}
          {!segment && <span className="shrink-0 text-fg-muted">{dimension}</span>}{' '}
          {!segment && <span className="shrink-0 text-fg-subtle">{operator}</span>}{' '}
          <span className="truncate font-medium text-fg">{values}</span>
        </button>
        <button
          type="button"
          onClick={onRemove}
          aria-label={t('Remove filter {label}', { label })}
          className="relative mr-1 inline-flex size-5 shrink-0 items-center justify-center rounded-full text-fg-muted hover:bg-muted hover:text-fg before:absolute before:top-1/2 before:left-1/2 before:size-6 before:-translate-1/2 before:content-[''] pointer-coarse:before:size-11"
        >
          <X aria-hidden="true" className="size-3.5" />
        </button>
      </span>
    </span>
  )
}
