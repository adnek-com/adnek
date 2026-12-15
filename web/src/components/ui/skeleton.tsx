import type * as React from 'react'
import { useEffect, useState } from 'react'
import { cn } from '@/lib/utils'

/**
 * §6 Skeleton at the final size. Appears only after 150 ms so fast loads do not flash;
 * static, no animation.
 */
export function Skeleton({
  className,
  delay = 150,
  ...props
}: React.ComponentProps<'div'> & { delay?: number }) {
  const [visible, setVisible] = useState(delay === 0)
  useEffect(() => {
    if (delay === 0) return
    const item = setTimeout(() => setVisible(true), delay)
    return () => clearTimeout(item)
  }, [delay])
  return (
    <div
      aria-hidden="true"
      className={cn('rounded-sm', visible ? 'bg-muted' : 'bg-transparent', className)}
      {...props}
    />
  )
}
