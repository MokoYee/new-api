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
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { LogUsernameFilterCombobox } from '../log-username-filter-combobox'

const usersApiMocks = vi.hoisted(() => ({
  searchUsers: vi.fn(),
  getAgentManagedUsers: vi.fn(),
}))

vi.mock('../../../users/api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../../users/api')>()),
  searchUsers: usersApiMocks.searchUsers,
  getAgentManagedUsers: usersApiMocks.getAgentManagedUsers,
}))

const queryClients: QueryClient[] = []

async function renderUsernameFilter(props?: {
  dataScope?: 'all' | 'managed' | 'analytics'
  container?: HTMLElement
  onValueChange?: (value: string | undefined, userId?: number) => void
}) {
  const i18n = createInstance()
  await i18n.init({
    lng: 'en',
    resources: {
      en: {
        translation: {
          Username: 'Username',
          'Search usernames...': 'Search usernames...',
          'No users found': 'No users found',
          'All Users': 'All Users',
        },
      },
    },
  })
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  queryClients.push(queryClient)
  const view = render(
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <LogUsernameFilterCombobox
          dataScope={props?.dataScope}
          onValueChange={props?.onValueChange ?? (() => undefined)}
        />
      </I18nextProvider>
    </QueryClientProvider>,
    props?.container ? { container: props.container } : undefined
  )
  return view
}

async function openUsernameFilter(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole('combobox', { name: 'Username' }))
  return screen.findByPlaceholderText('Search usernames...')
}

function openUsernameFilterWithFakeTimers() {
  fireEvent.click(screen.getByRole('combobox', { name: 'Username' }))
  return screen.getByPlaceholderText('Search usernames...')
}

describe('username filter search', () => {
  beforeEach(() => {
    usersApiMocks.searchUsers.mockImplementation(
      async (params: { keyword: string }) => ({
        success: true,
        data: {
          items: [
            {
              id: 42,
              username: params.keyword,
              display_name: params.keyword,
            },
          ],
        },
      })
    )
    usersApiMocks.getAgentManagedUsers.mockImplementation(
      async (params: { keyword: string }) => {
        const username = params.keyword || 'managed-user'
        return {
          success: true,
          data: {
            items: [
              {
                id: 42,
                username,
                display_name:
                  username === 'managed-user' ? 'Managed User' : username,
              },
            ],
          },
        }
      }
    )
  })

  afterEach(() => {
    cleanup()
    for (const queryClient of queryClients.splice(0)) queryClient.clear()
    vi.useRealTimers()
    vi.clearAllMocks()
    vi.restoreAllMocks()
    useAuthStore.getState().auth.setUser(null)
  })

  test('queries only the final keyword after continuous input settles', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    await renderUsernameFilter()
    const input = openUsernameFilterWithFakeTimers()

    fireEvent.change(input, { target: { value: 'j' } })
    fireEvent.change(input, { target: { value: 'ji' } })
    fireEvent.change(input, { target: { value: 'jiyao' } })
    await act(async () => vi.advanceTimersByTimeAsync(399))
    expect(usersApiMocks.searchUsers).not.toHaveBeenCalled()

    await act(async () => vi.advanceTimersByTimeAsync(1))
    expect(usersApiMocks.searchUsers).toHaveBeenCalledTimes(1)
    expect(usersApiMocks.searchUsers).toHaveBeenCalledWith({
      keyword: 'jiyao',
      p: 1,
      page_size: 20,
    })
  })

  test('uses minimal username options for a user with extended analytics access', async () => {
    useAuthStore.getState().auth.setUser({
      id: 41,
      username: 'analyst',
      role: 1,
      permissions: { analytics_scope: true },
    })
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: [{ id: 42, username: 'alice', display_name: 'Alice' }],
      },
    })
    await renderUsernameFilter({ dataScope: 'analytics' })
    const user = userEvent.setup()
    const input = await openUsernameFilter(user)
    expect(get).not.toHaveBeenCalled()
    await user.type(input, 'alice')
    expect(await screen.findByText('alice')).toBeVisible()
    expect(get).toHaveBeenCalledWith('/api/usage-stats/user-options', {
      params: { keyword: 'alice' },
    })
    expect(usersApiMocks.searchUsers).not.toHaveBeenCalled()
    expect(usersApiMocks.getAgentManagedUsers).not.toHaveBeenCalled()
  })

  test('waits for input method composition to finish before querying', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    await renderUsernameFilter()
    const input = openUsernameFilterWithFakeTimers()

    fireEvent.compositionStart(input)
    fireEvent.change(input, { target: { value: 'jiyao' } })
    await act(async () => vi.advanceTimersByTimeAsync(800))
    expect(usersApiMocks.searchUsers).not.toHaveBeenCalled()

    fireEvent.change(input, { target: { value: '嘉瑶' } })
    fireEvent.compositionEnd(input)
    await act(async () => vi.advanceTimersByTimeAsync(400))
    expect(usersApiMocks.searchUsers).toHaveBeenCalledTimes(1)
    expect(usersApiMocks.searchUsers).toHaveBeenCalledWith({
      keyword: '嘉瑶',
      p: 1,
      page_size: 20,
    })
  })

  test('uses the managed-user endpoint for an agent scope', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    await renderUsernameFilter({ dataScope: 'managed' })
    const input = openUsernameFilterWithFakeTimers()

    fireEvent.change(input, { target: { value: 'alice' } })
    await act(async () => vi.advanceTimersByTimeAsync(400))

    expect(usersApiMocks.getAgentManagedUsers).toHaveBeenNthCalledWith(1, {
      keyword: '',
      p: 1,
      page_size: 20,
    })
    expect(usersApiMocks.getAgentManagedUsers).toHaveBeenNthCalledWith(2, {
      keyword: 'alice',
      p: 1,
      page_size: 20,
    })
    expect(usersApiMocks.searchUsers).not.toHaveBeenCalled()
  })

  test('loads managed users when an agent opens the filter without a keyword', async () => {
    const user = userEvent.setup()
    await renderUsernameFilter({ dataScope: 'managed' })
    await openUsernameFilter(user)

    expect(await screen.findByText('managed-user (Managed User)')).toBeVisible()
    expect(usersApiMocks.getAgentManagedUsers).toHaveBeenCalledWith({
      keyword: '',
      p: 1,
      page_size: 20,
    })
    expect(usersApiMocks.searchUsers).not.toHaveBeenCalled()
  })

  test('keeps the options popup inside a mobile filter drawer', async () => {
    const drawer = document.createElement('div')
    drawer.dataset.slot = 'drawer-content'
    const container = document.createElement('div')
    drawer.append(container)
    document.body.append(drawer)
    const user = userEvent.setup()
    await renderUsernameFilter({ container })

    await openUsernameFilter(user)
    await waitFor(() => {
      const popup = document.querySelector<HTMLElement>(
        '[data-slot="popover-content"]'
      )
      expect(popup?.closest('[data-slot="drawer-content"]')).toBe(drawer)
    })
  })

  test('selects a statistics username inside a mobile filter drawer', async () => {
    const drawer = document.createElement('div')
    drawer.dataset.slot = 'drawer-content'
    const container = document.createElement('div')
    drawer.append(container)
    document.body.append(drawer)
    const onChange = vi.fn()
    vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: [{ id: 42, username: 'alice', display_name: 'Alice' }],
      },
    })
    const user = userEvent.setup()
    await renderUsernameFilter({
      container,
      dataScope: 'analytics',
      onValueChange: onChange,
    })
    const input = await openUsernameFilter(user)
    await user.type(input, 'alice')
    const option = await screen.findByRole('option', { name: 'alice' })
    expect(drawer.contains(option)).toBe(true)
    await user.click(option)
    expect(onChange).toHaveBeenCalledWith('alice', 42)
    expect(screen.getByRole('combobox', { name: 'Username' })).toHaveAttribute(
      'aria-expanded',
      'false'
    )
  })
})
