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
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { MaterialLogsStats } from '../material-logs-stats'

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

test('shows both QPM capsules and updates the username filter without sending date bounds', async () => {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    let data = { peak_24h: 12, current: 5 }
    if (url.includes('channel_id=90')) {
      data = { peak_24h: 4, current: 2 }
    } else if (url.includes('username=alice')) {
      data = { peak_24h: 7, current: 3 }
    }
    return { data: { success: true, data } }
  })
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const logs = createRoute({
    getParentRoute: () => auth,
    path: '/usage-logs/$section',
    component: MaterialLogsStats,
    validateSearch: (search: Record<string, unknown>) => search,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([logs])]),
    history: createMemoryHistory({
      initialEntries: ['/usage-logs/material?startTime=1000&endTime=2000'],
    }),
  })
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )

  expect(await screen.findByText('12')).toBeVisible()
  const current = screen.getByText('QPM')
  const peak = screen.getByText('24H Max QPM')
  expect(current).toBeVisible()
  expect(peak).toBeVisible()
  expect(
    current.compareDocumentPosition(peak) & Node.DOCUMENT_POSITION_FOLLOWING
  ).not.toBe(0)
  for (const label of [current, peak]) {
    expect(label.parentElement).toHaveClass('h-7', 'rounded-md', 'text-xs')
    expect(label.parentElement).not.toHaveClass('rounded-full')
  }
  expect(screen.getByText('5')).toBeVisible()
  await router.navigate({
    to: '/usage-logs/$section',
    params: { section: 'material' },
    search: { username: 'alice', startTime: 1000, endTime: 2000 },
  })
  await waitFor(() => expect(screen.getByText('7')).toBeVisible())
  expect(screen.getByText('3')).toBeVisible()
  expect(get).toHaveBeenCalledWith(
    '/api/video-material-log/stat?username=alice'
  )
  expect(get.mock.calls.every(([url]) => !url.includes('timestamp'))).toBe(true)
  await router.navigate({
    to: '/usage-logs/$section',
    params: { section: 'material' },
    search: { username: 'alice', startTime: 3000, endTime: 4000 },
  })
  expect(screen.getByText('7')).toBeVisible()
  expect(get).toHaveBeenCalledTimes(2)
  await router.navigate({
    to: '/usage-logs/$section',
    params: { section: 'material' },
    search: { username: 'alice', channel: '90' },
  })
  await waitFor(() => expect(screen.getByText('4')).toBeVisible())
  expect(screen.getByText('2')).toBeVisible()
  expect(get).toHaveBeenCalledWith(
    '/api/video-material-log/stat?channel_id=90&username=alice'
  )
  queryClient.clear()
})
