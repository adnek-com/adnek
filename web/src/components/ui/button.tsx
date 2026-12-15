import { cva, type VariantProps } from 'class-variance-authority'
import { Loader2 } from 'lucide-react'
import { Slot } from 'radix-ui'
import type * as React from 'react'
import { cn } from '@/lib/utils'
import { Tooltip } from './tooltip'

/**
 * §6 Button. Hover is instant (no transition), disabled = 50 % opacity. Prefer aria-disabled with a
 * reason for unavailable actions; form submit buttons stay enabled and validate on submit.
 */
export const buttonVariants = cva(
  [
    'inline-flex shrink-0 items-center justify-center gap-1.5 whitespace-nowrap rounded-md font-medium',
    'text-body select-none',
    'disabled:pointer-events-none disabled:opacity-50 aria-disabled:cursor-not-allowed aria-disabled:opacity-50',
    '[&_svg]:size-4 [&_svg]:shrink-0 [&_svg]:stroke-[1.75]',
  ],
  {
    variants: {
      variant: {
        primary:
          'bg-primary text-primary-fg hover:bg-primary-hover active:bg-primary-active aria-busy:bg-primary-hover',
        secondary: 'border border-border-input bg-card text-fg hover:bg-muted active:bg-selected',
        ghost: 'text-fg-muted hover:bg-muted hover:text-fg active:bg-selected',
        danger: 'bg-danger text-danger-fg hover:bg-danger-hover active:bg-danger-active',
        link: 'link hit-area h-auto min-h-0 px-0 text-fg',
      },
      size: {
        md: 'min-h-(--control-h) px-3',
        sm: 'min-h-(--control-h-sm) px-2.5',
        icon: 'size-(--control-h) min-h-(--control-h) min-w-(--control-h)',
        // Inside a chip or tag: 20 px visual, the hit area still reaches the minimum target.
        'icon-xs': 'hit-area size-5 min-h-5 min-w-5 rounded-sm',
        'icon-sm': 'size-(--control-h-sm) min-h-(--control-h-sm) min-w-(--control-h-sm) hit-area',
      },
    },
    compoundVariants: [{ variant: 'link', className: 'min-h-0 px-0' }],
    defaultVariants: { variant: 'secondary', size: 'md' },
  },
)

type ButtonProps = React.ComponentProps<'button'> &
  VariantProps<typeof buttonVariants> & {
    asChild?: boolean
    /** Shows a spinner instead of the leading icon; label and width stay. */
    loading?: boolean
  }

export function Button({
  className,
  variant,
  size,
  asChild = false,
  loading = false,
  children,
  type,
  ...props
}: ButtonProps) {
  const Comp = asChild ? Slot.Root : 'button'
  return (
    <Comp
      // Toolbar trims a trailing ghost button by its padding (v3 §2.3); hook for layout CSS only.
      data-variant={variant ?? 'secondary'}
      className={cn(buttonVariants({ variant, size }), className)}
      type={asChild ? undefined : (type ?? 'button')}
      aria-busy={loading || undefined}
      {...props}
    >
      {loading && !asChild ? (
        <>
          <Loader2 aria-hidden="true" className="animate-spin motion-reduce:animate-none" />
          {stripLeadingIcon(children)}
        </>
      ) : (
        children
      )}
    </Comp>
  )
}

function stripLeadingIcon(children: React.ReactNode): React.ReactNode {
  if (!Array.isArray(children)) return children
  const [first, ...rest] = children
  const isIcon =
    first &&
    typeof first === 'object' &&
    'props' in first &&
    (first.props as { 'aria-hidden'?: unknown })['aria-hidden']
  return isIcon ? rest : children
}

/** Icon-only button: `label` is required and also shown as a tooltip (§6 IconButton). */
export function IconButton({
  label,
  tooltip = true,
  size = 'icon',
  variant = 'ghost',
  children,
  ...props
}: Omit<ButtonProps, 'size' | 'aria-label'> & {
  label: string
  tooltip?: boolean
  size?: 'icon' | 'icon-sm' | 'icon-xs'
}) {
  const button = (
    <Button aria-label={label} size={size} variant={variant} {...props}>
      {children}
    </Button>
  )
  return tooltip ? <Tooltip content={label}>{button}</Tooltip> : button
}
