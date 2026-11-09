import { createFileRoute, redirect } from '@tanstack/react-router'
import { z } from 'zod'

import { OAuthConsent } from '@/features/oauth-apps/consent'
import { resolveAuthentication } from '@/lib/auth-session'
import { useAuthStore } from '@/stores/auth-store'

export const Route = createFileRoute('/oauth2/consent')({
  validateSearch: z.object({
    request: z.string().regex(/^[A-Za-z0-9_-]{43}$/),
  }),
  beforeLoad: async ({ location }) => {
    await resolveAuthentication()
    if (!useAuthStore.getState().auth.accessToken) {
      throw redirect({ to: '/sign-in', search: { redirect: location.href } })
    }
  },
  component: ConsentRoute,
})
function ConsentRoute() {
  return <OAuthConsent request={Route.useSearch().request} />
}
