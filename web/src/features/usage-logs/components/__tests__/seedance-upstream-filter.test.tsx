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
import { getCoreRowModel, useReactTable } from '@tanstack/react-table'
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { SeedanceLogsFilterBar } from '../seedance-logs-filter-bar'
import { UsageLogsProvider } from '../usage-logs-provider'

let client: QueryClient | undefined

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
})

function FilterFixture() {
  const table = useReactTable({
    data: [],
    columns: [],
    getCoreRowModel: getCoreRowModel(),
  })
  return (
    <UsageLogsProvider>
      <SeedanceLogsFilterBar table={table} />
    </UsageLogsProvider>
  )
}

async function renderFilter(
  initialEntry = '/usage-logs/video',
  role: number = ROLE.ADMIN
) {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'viewer', role })
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data: [] } })
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const logs = createRoute({
    getParentRoute: () => auth,
    path: '/usage-logs/$section',
    component: FilterFixture,
    validateSearch: (search: Record<string, unknown>) => search,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([logs])]),
    history: createMemoryHistory({ initialEntries: [initialEntry] }),
  })
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  await screen.findByRole('button', { name: 'Search' })
  return router
}

afterEach(() => {
  cleanup()
  client?.clear()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.setUser(null)
})

it('keeps video type in the expanded filters and applies the selected type on Search', async () => {
  const user = userEvent.setup()
  const router = await renderFilter('/usage-logs/video?page=3')
  expect(
    screen.queryByRole('combobox', { name: 'Video Type' })
  ).not.toBeInTheDocument()

  const toggle = screen.getByRole('button', { name: /^Expand/ })
  await user.click(toggle)
  expect(toggle).toHaveAttribute('aria-expanded', 'true')
  expect(screen.getByPlaceholderText('Token Name')).toBeVisible()
  expect(screen.getByPlaceholderText('Group')).toBeVisible()
  expect(
    screen.getByRole('textbox', { name: 'Upstream Task ID' })
  ).toBeVisible()
  expect(screen.getByPlaceholderText('Channel ID')).toBeVisible()
  await user.click(screen.getByRole('combobox', { name: 'Video Type' }))
  await user.click(screen.getByRole('option', { name: /^Wan$/ }))
  expect(router.state.location.search).not.toHaveProperty('videoType')
  expect(toggle).toHaveTextContent('1')

  await user.click(toggle)
  expect(toggle).toHaveAttribute('aria-expanded', 'false')
  expect(
    screen.queryByRole('combobox', { name: 'Video Type' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({
      page: 1,
      videoType: 'wan',
    })
  )
  await user.click(screen.getByRole('button', { name: 'Reset' }))
  await waitFor(() =>
    expect(router.state.location.search).not.toHaveProperty('videoType')
  )
  expect(toggle).not.toHaveTextContent('1')
})

it('counts a video type restored from the URL while the advanced filters are collapsed', async () => {
  const user = userEvent.setup()
  const router = await renderFilter('/usage-logs/video?videoType=wan')
  const toggle = screen.getByRole('button', { name: /^Expand/ })
  expect(toggle).toHaveTextContent('1')
  expect(screen.getByRole('button', { name: 'Reset' })).toBeEnabled()

  await user.click(toggle)
  const select = screen.getByRole('combobox', { name: 'Video Type' })
  expect(select).toHaveTextContent('Wan')
  await user.click(select)
  await user.click(screen.getByRole('option', { name: /^All Video Types$/ }))
  await user.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(router.state.location.search).not.toHaveProperty('videoType')
  )
})

it('shows the video type selector once inside the mobile filter drawer', async () => {
  const originalMatchMedia = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...originalMatchMedia(query),
    matches: query === '(max-width: 640px)',
  }))
  const user = userEvent.setup()
  await renderFilter()
  expect(
    screen.queryByRole('combobox', { name: 'Video Type' })
  ).not.toBeInTheDocument()

  await user.click(screen.getByRole('button', { name: /^Filter/ }))
  const drawer = await screen.findByRole('dialog', { name: 'Filter' })
  expect(
    within(drawer).getAllByRole('combobox', { name: 'Video Type' })
  ).toHaveLength(1)
})

it('submits the administrator upstream filter on Search and clears it on Reset', async () => {
  const user = userEvent.setup()
  const router = await renderFilter('/usage-logs/video?page=3')
  expect(
    screen.queryByRole('textbox', { name: 'Upstream Task ID' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: /^Expand/ }))
  const input = screen.getByRole('textbox', { name: 'Upstream Task ID' })

  await user.type(input, '  provider-task-1  ')
  expect(router.state.location.search).not.toHaveProperty('upstreamTaskId')
  await user.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({
      page: 1,
      upstreamTaskId: 'provider-task-1',
    })
  )
  await user.click(screen.getByRole('button', { name: 'Reset' }))
  await waitFor(() =>
    expect(router.state.location.search).not.toHaveProperty('upstreamTaskId')
  )
  expect(input).toHaveValue('')
})

it('restores an upstream filter from the URL and applies edits with Enter', async () => {
  const user = userEvent.setup()
  const router = await renderFilter(
    '/usage-logs/video?upstreamTaskId=provider-task-1'
  )
  expect(screen.getByRole('button', { name: /^Reset/ })).toBeEnabled()
  expect(screen.getByRole('button', { name: /^Expand/ })).toHaveTextContent('1')
  await user.click(screen.getByRole('button', { name: /^Expand/ }))
  const input = screen.getByRole('textbox', { name: 'Upstream Task ID' })
  expect(input).toHaveValue('provider-task-1')

  await user.clear(input)
  await user.type(input, 'provider-task-2{Enter}')
  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({
      page: 1,
      upstreamTaskId: 'provider-task-2',
    })
  )
})

it('submits the request ID filter for video logs', async () => {
  const user = userEvent.setup()
  const router = await renderFilter('/usage-logs/video')
  await user.click(screen.getByRole('button', { name: /^Expand/ }))
  const input = screen.getByRole('textbox', { name: 'Request ID' })

  await user.type(input, 'request-video-1')
  await user.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({
      page: 1,
      requestId: 'request-video-1',
    })
  )
})

it.each([1, ROLE.AGENT])(
  'hides and drops an injected upstream filter for role %s',
  async (role) => {
    const user = userEvent.setup()
    const router = await renderFilter(
      '/usage-logs/video?upstreamTaskId=private-task',
      role
    )
    await user.click(screen.getByRole('button', { name: /^Expand/ }))
    expect(
      screen.queryByRole('textbox', { name: 'Upstream Task ID' })
    ).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Search' }))
    await waitFor(() =>
      expect(router.state.location.search).not.toHaveProperty('upstreamTaskId')
    )
  }
)
