import { useCallback, useEffect, useState } from 'react'
import { toast } from '@/components/ui/toast'
import { t } from '@/lib/i18n'

/**
 * Copies text and always says what happened: blocked clipboards get an error toast, not "Copied".
 * `quiet`: no success toast, for buttons that show "Copied" themselves (useCopy).
 */
export async function copyText(
  text: string,
  what = t('Value'),
  { quiet = false }: { quiet?: boolean } = {},
): Promise<boolean> {
  try {
    if (!navigator.clipboard) throw new Error('unavailable')
    await navigator.clipboard.writeText(text)
    if (!quiet) toast({ title: t('{what} copied', { what }), tone: 'success' })
    return true
  } catch {
    toast({
      title: t("Couldn't copy {what}", { what: what.toLowerCase() }),
      description: t('The browser blocked clipboard access. Select the text and copy it manually.'),
      tone: 'error',
    })
    return false
  }
}

/** Inline copy buttons: `copied` is true for 2 s after a copy; a blocked clipboard toasts (copyText). */
export function useCopy(what?: string): {
  copied: boolean
  copy: (text: string) => Promise<boolean>
} {
  const [copied, setCopied] = useState(false)
  useEffect(() => {
    if (!copied) return
    const item = setTimeout(() => setCopied(false), 2000)
    return () => clearTimeout(item)
  }, [copied])
  const copy = useCallback(
    async (text: string) => {
      const ok = await copyText(text, what, { quiet: true })
      setCopied(ok)
      return ok
    },
    [what],
  )
  return { copied, copy }
}
