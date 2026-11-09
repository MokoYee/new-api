import { createFileRoute } from '@tanstack/react-router'

import { OAuthApps } from '@/features/oauth-apps'

export const Route = createFileRoute(
  '/_authenticated/system-settings/oauth-apps'
)({ component: OAuthApps })
