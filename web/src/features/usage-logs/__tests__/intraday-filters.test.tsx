import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { IntradayUsageStatisticsTable } from '../components/intraday-usage-statistics-table'
import { UsageLogsProvider } from '../components/usage-logs-provider'

const originalAuth = useAuthStore.getState().auth
let client: QueryClient
let reportRequests: URLSearchParams[]

beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  reportRequests = []
  localStorage.clear()
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'root',
    role: ROLE.SUPER_ADMIN,
  })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/usage-stats/user-options') {
      return {
        data: {
          success: true,
          data: [{ id: 2, username: 'alice', display_name: '' }],
        },
      }
    }
    if (url.startsWith('/api/usage-stats/intraday/user?')) {
      reportRequests.push(new URL(url, 'https://example.test').searchParams)
      return {
        data: {
          success: true,
          data: {
            items: [],
            total: 0,
            stat_date: '2026-10-13',
            as_of: '',
            provisional: true,
            quota_per_unit: 500000,
          },
        },
      }
    }
    throw new Error(`Unexpected request: ${url}`)
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.setState({ auth: originalAuth })
  localStorage.clear()
  vi.restoreAllMocks()
})

test('search applies the selected user and channel together, and reset clears both', async () => {
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={client}>
      <UsageLogsProvider>
        <IntradayUsageStatisticsTable columns={[]} reportTypeFilter={null} />
      </UsageLogsProvider>
    </QueryClientProvider>
  )
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Search' })).toBeEnabled()
  )

  await user.click(screen.getByRole('combobox', { name: 'Username' }))
  await user.type(screen.getByPlaceholderText('Search usernames...'), 'alice')
  await user.click(await screen.findByRole('option', { name: 'alice' }))
  await user.type(screen.getByPlaceholderText('Channel ID'), '42')

  // 筛选草稿不触发查询，只有搜索才同时提交两个条件。
  expect(reportRequests.at(-1)?.has('username')).toBe(false)
  expect(reportRequests.at(-1)?.has('channel_id')).toBe(false)
  await user.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() => {
    expect(reportRequests.at(-1)?.get('username')).toBe('alice')
    expect(reportRequests.at(-1)?.get('channel_id')).toBe('42')
  })

  await user.click(screen.getByRole('button', { name: 'Reset' }))
  expect(screen.getByRole('combobox', { name: 'Username' })).toBeVisible()
  expect(screen.getByPlaceholderText('Channel ID')).toHaveValue('')
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Search' })).toBeEnabled()
  )
  await user.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() => {
    expect(reportRequests.at(-1)?.has('username')).toBe(false)
    expect(reportRequests.at(-1)?.has('channel_id')).toBe(false)
  })
})
