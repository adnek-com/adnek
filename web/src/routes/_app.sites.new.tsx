import { createFileRoute } from '@tanstack/react-router'
import { AddSite } from '@/features/sites/add-site'

export const Route = createFileRoute('/_app/sites/new')({ component: AddSite })
