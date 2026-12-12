import { createFileRoute } from '@tanstack/react-router'
import { SalesPage } from '@/features/ecommerce/ecommerce-pages'

/** Ecommerce › Sales. */
export const Route = createFileRoute('/_app/sites/$siteId/ecommerce/')({ component: SalesPage })
