import { type ClassValue, clsx } from 'clsx'
import { extendTailwindMerge } from 'tailwind-merge'

// Teach tailwind-merge the custom type roles and shadows (styles.css @theme), otherwise it
// treats `text-body` as a color and drops it next to `text-fg`.
const twMerge = extendTailwindMerge({
  extend: {
    theme: {
      text: [
        'hero',
        'kpi-display',
        'kpi',
        'title1',
        'title2',
        'headline',
        'body',
        'callout',
        'caption',
        'tick',
        'prose',
      ],
      shadow: ['floating', 'dialog'],
    },
  },
})

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}
