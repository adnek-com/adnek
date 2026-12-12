import { initI18n } from '@/lib/i18n'
import './styles.css'

// UI strings first: app modules may call t() at module level (lib/i18n).
void initI18n().then(() => import('./app'))
