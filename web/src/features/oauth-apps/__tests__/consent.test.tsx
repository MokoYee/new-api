import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { OAuthConsent } from '../consent'
import type { Interaction } from '../types'

const request = 'a'.repeat(43)
let interaction: Interaction

beforeEach(() => {
  interaction = {
    client: {
      client_id: 'sso_test',
      name: 'Test application',
      description: 'Application sign-in',
      homepage: 'https://sub.example',
      logo_url: '',
      redirect_uris: ['https://sub.example/callback'],
      scopes: ['user'],
      enabled: true,
      revision: 1,
      created_at: 1,
    },
    username: 'zhangsan',
    system_name: 'NewAPI',
    scope: ['user'],
    csrf_token: 'bound-csrf',
    expires_at: Math.floor(Date.now() / 1000) + 600,
  }
  vi.spyOn(api, 'get').mockImplementation(async () => ({
    data: { success: true, data: interaction },
  }))
})
afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})
function renderPage() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <OAuthConsent request={request} />
    </QueryClientProvider>
  )
}

describe('OAuth consent', () => {
  it('shows the registered application, current account and exact requested permissions', async () => {
    renderPage()
    expect(
      await screen.findByRole('heading', { name: 'Test application' })
    ).toBeTruthy()
    expect(screen.getAllByText('zhangsan')).toHaveLength(1)
    expect(screen.queryByText('@zhangsan')).toBeNull()
    expect(
      screen.getByText('This application requests your user information.')
    ).toBeTruthy()
    expect(
      screen
        .getByRole('link', { name: 'https://sub.example' })
        .getAttribute('rel')
    ).toContain('noreferrer')
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeTruthy()
    expect(
      screen.getByRole('button', { name: 'Agree and continue' })
    ).toBeTruthy()
  })
  it.each([
    { button: 'Cancel', allow: false },
    { button: 'Agree and continue', allow: true },
  ])(
    'sends a CSRF-bound decision for $button and blocks repeated clicks while pending',
    async ({ button, allow }) => {
      const user = userEvent.setup()
      let reject: (reason: Error) => void = () => undefined
      vi.spyOn(api, 'post').mockImplementation(
        () =>
          new Promise((_resolve, fail) => {
            reject = fail
          })
      )
      renderPage()
      await user.click(await screen.findByRole('button', { name: button }))
      await waitFor(() =>
        expect(api.post).toHaveBeenCalledWith(
          `/api/sso/interaction/${request}`,
          JSON.stringify({ allow, csrf_token: 'bound-csrf' }),
          expect.anything()
        )
      )
      expect(
        screen.getByRole('button', { name: 'Cancel' }).hasAttribute('disabled')
      ).toBe(true)
      expect(
        screen
          .getByRole('button', { name: 'Agree and continue' })
          .hasAttribute('disabled')
      ).toBe(true)
      await act(async () => reject(new Error('network failure')))
      expect(await screen.findByRole('alert')).toBeTruthy()
    }
  )
  it('shows an unavailable state when the request is expired on the server', async () => {
    vi.mocked(api.get).mockResolvedValue({
      data: { success: false, message: 'Expired' },
    })
    renderPage()
    expect(await screen.findByText('Authorization unavailable')).toBeTruthy()
    expect(
      screen.queryByRole('button', { name: 'Agree and continue' })
    ).toBeNull()
  })
  it('disables both decisions when the displayed request has expired', async () => {
    interaction.expires_at = Math.floor(Date.now() / 1000) - 1
    renderPage()
    expect(
      (
        await screen.findByRole('button', { name: 'Agree and continue' })
      ).hasAttribute('disabled')
    ).toBe(true)
    expect(
      screen.getByRole('button', { name: 'Cancel' }).hasAttribute('disabled')
    ).toBe(true)
    expect(screen.getByRole('alert')).toBeTruthy()
  })
  it('uses the same concise message when personal token permission is granted', async () => {
    interaction.scope = ['user', 'personal_token']
    renderPage()
    expect(
      await screen.findByText(
        'This application requests your user information.'
      )
    ).toBeTruthy()
    expect(screen.queryByText('Personal system token')).toBeNull()
    expect(
      screen.queryByText('Authorization tokens expire after 15 minutes.')
    ).toBeNull()
    expect(
      screen.getByRole('button', { name: 'Agree and continue' })
    ).toBeTruthy()
  })
})
