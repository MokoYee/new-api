import { webcrypto } from 'node:crypto'

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { OAuthApps } from '../index'

const client = {
  client_id: 'sso_new',
  name: 'Test application',
  description: '',
  homepage: '',
  logo_url: '',
  redirect_uris: ['https://app.example/callback'],
  enabled: true,
  revision: 1,
  scopes: ['user'],
  created_at: 1,
}
const secret = 'one-time-client-secret'
beforeEach(() => {
  vi.stubGlobal('crypto', webcrypto)
  useAuthStore.getState().auth.setBundle({
    user: { id: 1, username: 'root', role: 100 },
    access_token: 'dashboard-access',
    token_type: 'Bearer',
    access_expires_at: 9999999999,
    session: {
      sid: 'test-session',
      current: true,
      login_method: 'password',
      ip: '',
      user_agent: '',
      created_at: 1,
      last_active_at: 1,
      expires_at: 9999999999,
    },
  })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/verify/methods') {
      return {
        data: {
          success: true,
          data: {
            scope: 'sso.client.manage',
            methods: [{ method: 'password', available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    if (url === '/api/sso/admin/status') {
      return {
        data: {
          success: true,
          data: {
            ready: true,
            discovery_url:
              'https://newapi.example/oauth2/.well-known/openid-configuration',
          },
        },
      }
    }
    return {
      data: {
        success: true,
        data: { items: [], total: 0, page: 1, page_size: 20 },
      },
    }
  })
})
afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('OAuth application management', () => {
  it('verifies the exact application change and keeps the one-time secret out of mutation caches', async () => {
    const user = userEvent.setup()
    const clipboard = vi
      .spyOn(navigator.clipboard, 'writeText')
      .mockResolvedValue()
    vi.spyOn(api, 'post').mockImplementation(async (url) => {
      if (url === '/api/verify') {
        return {
          data: {
            success: true,
            data: {
              proof_token: 'bound-proof',
              scope: 'sso.client.manage',
              method: 'password',
              expires_at: Math.floor(Date.now() / 1000) + 60,
            },
          },
        }
      }
      return {
        data: { success: true, data: { client, client_secret: secret } },
      }
    })
    const cache = new QueryClient({
      defaultOptions: {
        queries: { retry: false },
        mutations: { retry: false },
      },
    })
    render(
      <QueryClientProvider client={cache}>
        <OAuthApps />
      </QueryClientProvider>
    )
    expect(await screen.findByText('No OAuth applications yet.')).toBeTruthy()
    await user.click(
      screen.getByRole('button', { name: 'Create OAuth application' })
    )
    await user.type(
      screen.getByLabelText('Application name'),
      'Test application'
    )
    await user.type(
      screen.getByLabelText('Callback URLs (one per line)'),
      'https://app.example/callback'
    )
    const required = screen.getByRole('checkbox', { name: 'User information' })
    expect(required.getAttribute('aria-checked')).toBe('true')
    expect(required.getAttribute('aria-disabled')).toBe('true')
    await user.click(required)
    expect(required.getAttribute('aria-checked')).toBe('true')
    const personal = screen.getByRole('checkbox', {
      name: 'Personal system token',
    })
    expect(personal.getAttribute('aria-checked')).toBe('false')
    await user.click(personal)
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await user.type(
      await screen.findByLabelText('Password', { selector: 'input' }),
      'current-password'
    )
    await user.click(screen.getByRole('button', { name: 'Verify' }))
    expect(await screen.findByText(secret)).toBeTruthy()
    expect(
      within(
        screen.getByRole('dialog', { name: 'Client credentials' })
      ).queryByRole('button', { name: 'Copy to clipboard' })
    ).toBeNull()
    const copyCredentials = screen.getByRole('button', {
      name: 'Copy all credentials',
    })
    copyCredentials.focus()
    await user.keyboard('{Enter}')
    await waitFor(() =>
      expect(clipboard).toHaveBeenCalledWith(
        'client_id: sso_new\nclient_secret: one-time-client-secret'
      )
    )
    expect(copyCredentials).toHaveAccessibleName('Copied')
    const create = vi
      .mocked(api.post)
      .mock.calls.find(([url]) => url === '/api/sso/admin/clients')
    expect(create).toBeTruthy()
    const body = create?.[1] as string
    expect(JSON.parse(body).allow_personal_token).toBe(true)
    expect(JSON.parse(body).redirect_uris).toEqual([
      'https://app.example/callback',
    ])
    expect(create?.[2]?.headers).toMatchObject({
      'X-Security-Proof': 'bound-proof',
    })
    const verification = vi
      .mocked(api.post)
      .mock.calls.find(([url]) => url === '/api/verify')
    expect(verification).toBeDefined()
    if (!verification) throw new Error('Verification request missing')
    const context = (verification[1] as { context: { payload_hash: string } })
      .context
    const hash = await webcrypto.subtle.digest(
      'SHA-256',
      new TextEncoder().encode(body)
    )
    expect(context.payload_hash).toBe(Buffer.from(hash).toString('hex'))
    await waitFor(() =>
      expect(
        JSON.stringify(
          cache
            .getMutationCache()
            .getAll()
            .map((mutation) => mutation.state)
        )
      ).not.toContain(secret)
    )
    await act(async () => useAuthStore.getState().auth.reset())
    await waitFor(() => expect(screen.queryByText(secret)).toBeNull())
    expect(
      screen.queryByRole('button', { name: 'Copy all credentials' })
    ).toBeNull()
  })
})

it('keeps the form open and shows a duplicate application name next to the name field', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/verify') {
      return {
        data: {
          success: true,
          data: {
            proof_token: 'bound-proof',
            scope: 'sso.client.manage',
            method: 'password',
            expires_at: Math.floor(Date.now() / 1000) + 60,
          },
        },
      }
    }
    throw {
      response: {
        status: 409,
        data: { success: false, message: 'Application name already exists' },
      },
    }
  })
  const cache = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  render(
    <QueryClientProvider client={cache}>
      <OAuthApps />
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'Create OAuth application' })
  )
  await user.type(
    screen.getByLabelText('Application name'),
    'Existing application'
  )
  await user.type(
    screen.getByLabelText('Callback URLs (one per line)'),
    'https://app.example/callback'
  )
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await user.type(
    await screen.findByLabelText('Password', { selector: 'input' }),
    'current-password'
  )
  await user.click(screen.getByRole('button', { name: 'Verify' }))
  expect(await screen.findByRole('alert')).toHaveProperty(
    'textContent',
    'Application name already exists'
  )
  expect(
    screen.getByLabelText('Application name').getAttribute('aria-invalid')
  ).toBe('true')
  expect(screen.getByRole('button', { name: 'Save' })).toBeTruthy()
})
