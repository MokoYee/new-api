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
import {
  flexRender,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import type { MaterialLog } from '../../types'
import { useMaterialLogsColumns } from '../columns/material-logs-columns'
import { MaterialLogsFilterBar } from '../material-logs-filter-bar'
import { UsageLogsProvider } from '../usage-logs-provider'

const requestId = '202610270122080244435898268d9d68EkjODez'
const clients: QueryClient[] = []

function MaterialLogFixture(props: { log: MaterialLog }) {
  const table = useReactTable({
    data: [props.log],
    columns: useMaterialLogsColumns(),
    getCoreRowModel: getCoreRowModel(),
  })
  return (
    <UsageLogsProvider>
      <MaterialLogsFilterBar table={table} />
      <table>
        <tbody>
          {table.getRowModel().rows.map((row) => (
            <tr key={row.id}>
              {row
                .getVisibleCells()
                .filter((cell) =>
                  ['request_id', 'details'].includes(cell.column.id)
                )
                .map((cell) => (
                  <td key={cell.id}>
                    {flexRender(cell.column.columnDef.cell, cell.getContext())}
                  </td>
                ))}
            </tr>
          ))}
        </tbody>
      </table>
    </UsageLogsProvider>
  )
}

function renderMaterialLog(
  id = requestId,
  action = 'ReuploadAsset',
  logId?: string
) {
  const log: MaterialLog = {
    ...(logId ? { log_id: logId } : {}),
    request_id: id,
    created_at: 1,
    user_id: 1,
    token_id: 1,
    channel_id: 90,
    action,
    method: 'POST',
    path: '/api/v3/',
    status_code: 200,
    outcome: 'success',
    duration_ms: 1000,
  }
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.startsWith('/api/video-material-log/stat')
        ? { peak_24h: 0, current: 0 }
        : log,
    },
  }))
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const logs = createRoute({
    getParentRoute: () => auth,
    path: '/usage-logs/$section',
    component: () => <MaterialLogFixture log={log} />,
    validateSearch: (search: Record<string, unknown>) => search,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([logs])]),
    history: createMemoryHistory({ initialEntries: ['/usage-logs/material'] }),
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return get
}

afterEach(() => {
  cleanup()
  for (const client of clients.splice(0)) client.clear()
  vi.restoreAllMocks()
})

it.each([
  { action: 'ReuploadAsset', suffix: ':reupload:asset-one', separateId: false },
  {
    action: 'ReuploadAsset',
    suffix: ':reupload:asset-one:djrrkgwlohb5',
    separateId: true,
  },
  {
    action: 'AssetPollTimeout',
    suffix: ':poll-timeout:asset-one',
    separateId: true,
  },
])(
  'shows the original request ID for $action while querying the unique log',
  async ({ action, suffix, separateId }) => {
    const user = userEvent.setup()
    const writeText = vi.spyOn(navigator.clipboard, 'writeText')
    const logId = requestId + suffix
    const get = renderMaterialLog(
      separateId ? requestId : logId,
      action,
      separateId ? logId : undefined
    )

    const badge = await screen.findByText(requestId)
    await user.click(badge)
    expect(writeText).toHaveBeenCalledWith(requestId)

    await user.click(
      within(screen.getByRole('row')).getByRole('button', { name: 'View' })
    )
    const dialog = await screen.findByRole('dialog', {
      name: /Material Log Details/,
    })
    expect(await within(dialog).findByText(requestId)).toBeVisible()
    expect(screen.queryByText(logId)).not.toBeInTheDocument()
    expect(get).toHaveBeenCalledWith(
      `/api/video-material-log/${encodeURIComponent(logId)}`,
      { skipBusinessError: true, skipErrorHandler: true }
    )
  }
)

it.each([
  { id: requestId, expected: requestId },
  { id: '', expected: '-' },
])(
  'keeps the request ID display for user-created logs with ID "$id"',
  async ({ id, expected }) => {
    renderMaterialLog(id, 'CreateAsset')
    expect(await screen.findByRole('cell', { name: expected })).toBeVisible()
  }
)

it.each([false, true])(
  'places Channel ID before Request ID with mobile=%s',
  async (mobile) => {
    if (mobile) {
      const matchMedia = window.matchMedia
      vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
        ...matchMedia(query),
        matches: query === '(max-width: 640px)',
      }))
    }
    const user = userEvent.setup()
    renderMaterialLog()
    await screen.findByRole('row')
    if (mobile) {
      await user.click(screen.getByRole('button', { name: 'Filter' }))
    }

    const channel = await screen.findByPlaceholderText('Channel ID')
    const request = screen.getByPlaceholderText('Request ID')
    channel.focus()
    await user.tab()
    expect(request).toHaveFocus()
  }
)
