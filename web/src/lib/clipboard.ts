import { toast } from '@/components/ui/toast'
import { t } from '@/lib/i18n'

/** Copies text and always says what happened: blocked clipboards get an error toast, not "Copied". */
export async function copyText(text: string, what = t('Value')): Promise<boolean> {
  try {
    if (!navigator.clipboard) throw new Error('unavailable')
    await navigator.clipboard.writeText(text)
    toast({ title: t('{what} copied', { what }), tone: 'success' })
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
