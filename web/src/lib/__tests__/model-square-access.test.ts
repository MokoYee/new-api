/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import { createElement, type ReactNode } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { usePricingData } from '@/features/pricing/hooks/use-pricing-data'
import { api } from '@/lib/api'
import {
  canAccessModelSquare,
  getFreshModelSquareAccess,
} from '@/lib/nav-modules'
import { useAuthStore, type AuthUser } from '@/stores/auth-store'

const clients: QueryClient[] = []
const user: AuthUser = {
  id: 2,
  username: 'user',
  role: 1,
  permissions: { model_square_access: true },
}

function createClient() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  return client
}

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})

describe('canAccessModelSquare', () => {
  it('allows admins and explicitly granted common users', () => {
    expect(canAccessModelSquare({ id: 1, username: 'admin', role: 10 })).toBe(
      true
    )
    expect(
      canAccessModelSquare({
        id: 2,
        username: 'user',
        role: 1,
        permissions: { model_square_access: true },
      })
    ).toBe(true)
  })

  it('rejects anonymous, ungranted common users, and agents', () => {
    expect(canAccessModelSquare(null)).toBe(false)
    expect(canAccessModelSquare({ id: 2, username: 'user', role: 1 })).toBe(
      false
    )
    expect(
      canAccessModelSquare({
        id: 3,
        username: 'agent',
        role: 5,
        permissions: { model_square_access: true },
      })
    ).toBe(false)
  })

  it('does not depend on the module require-auth setting', () => {
    expect(
      canAccessModelSquare({
        id: 2,
        username: 'user',
        role: 1,
        permissions: { model_square_access: false },
      })
    ).toBe(false)
  })
})

describe('model square permission refresh', () => {
  it('rechecks each entry and removes catalog and metrics caches after revocation', async () => {
    const client = createClient()
    useAuthStore.getState().auth.setUser(user)
    client.setQueryData(['pricing', user.id], { models: ['old-model'] })
    client.setQueryData(['perf-metrics', user.id, 'old-model'], {})
    client.setQueryData(['perf-metrics-summary', 24], {})
    client.setQueryData(['usage-logs'], ['keep'])
    const revoked = { ...user, permissions: { model_square_access: false } }
    const request = vi
      .spyOn(api, 'get')
      .mockResolvedValueOnce({ data: { success: true, data: user } })
      .mockResolvedValueOnce({ data: { success: true, data: revoked } })

    expect(await getFreshModelSquareAccess(client)).toBe(true)
    expect(await getFreshModelSquareAccess(client)).toBe(false)

    expect(request).toHaveBeenCalledTimes(2)
    expect(request).toHaveBeenCalledWith('/api/user/self', {
      skipErrorHandler: true,
    })
    expect(useAuthStore.getState().auth.user).toEqual(revoked)
    expect(client.getQueryData(['pricing', user.id])).toBeUndefined()
    expect(
      client.getQueryData(['perf-metrics', user.id, 'old-model'])
    ).toBeUndefined()
    expect(client.getQueryData(['perf-metrics-summary', 24])).toBeUndefined()
    expect(client.getQueryData(['usage-logs'])).toEqual(['keep'])
  })

  it('allows a newly granted user without requiring a browser refresh', async () => {
    const client = createClient()
    useAuthStore.getState().auth.setUser({ ...user, permissions: {} })
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: user },
    })

    expect(await getFreshModelSquareAccess(client)).toBe(true)
    expect(canAccessModelSquare(useAuthStore.getState().auth.user)).toBe(true)
  })

  it.each(['network failure', 'business failure'])(
    'fails closed and clears cached data on %s',
    async (failure) => {
      const client = createClient()
      useAuthStore.getState().auth.setUser(user)
      client.setQueryData(['pricing', user.id], { models: ['old-model'] })
      const request = vi.spyOn(api, 'get')
      if (failure === 'network failure') {
        request.mockRejectedValue(new Error('unavailable'))
      } else {
        request.mockResolvedValue({ data: { success: false } })
      }
      expect(await getFreshModelSquareAccess(client)).toBe(false)
      expect(client.getQueryData(['pricing', user.id])).toBeUndefined()
    }
  )

  it('does not overwrite a different account with a delayed response', async () => {
    const client = createClient()
    useAuthStore.getState().auth.setUser(user)
    const otherUser = { ...user, id: 3, username: 'other-user' }
    vi.spyOn(api, 'get').mockImplementation(async () => {
      useAuthStore.getState().auth.setUser(otherUser)
      return { data: { success: true, data: user } }
    })
    expect(await getFreshModelSquareAccess(client)).toBe(false)
    expect(useAuthStore.getState().auth.user).toEqual(otherUser)
  })
})

describe('model square catalog cache', () => {
  it('refetches on reentry and hides old data after a rejected request', async () => {
    const client = createClient()
    useAuthStore.getState().auth.setUser(user)
    const catalog = {
      success: true,
      data: [
        {
          id: 1,
          model_name: 'old-model',
          quota_type: 0,
          model_ratio: 1,
          completion_ratio: 1,
          enable_groups: [],
        },
      ],
      vendors: [],
    }
    const request = vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/status') return { data: { success: true, data: {} } }
      return { data: catalog }
    })
    const wrapper = (props: { children: ReactNode }) =>
      createElement(QueryClientProvider, { client }, props.children)
    const first = renderHook(() => usePricingData(), { wrapper })
    await waitFor(() => expect(first.result.current.models).toHaveLength(1))
    first.unmount()
    request.mockImplementation(async (url) => {
      if (url === '/api/status') return { data: { success: true, data: {} } }
      return { data: { success: false, message: 'permission revoked' } }
    })

    const second = renderHook(() => usePricingData(), { wrapper })
    await waitFor(() => expect(second.result.current.error).toBeTruthy())
    expect(second.result.current.models).toEqual([])
    expect(second.result.current.vendors).toEqual([])
    expect(
      request.mock.calls.filter(([url]) => url === '/api/pricing')
    ).toHaveLength(2)

    act(() =>
      useAuthStore.getState().auth.setUser({ ...user, permissions: {} })
    )
    expect(second.result.current.models).toEqual([])
  })
})
