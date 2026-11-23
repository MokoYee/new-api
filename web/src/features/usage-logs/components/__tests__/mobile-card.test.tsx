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
  getCoreRowModel,
  useReactTable,
  type VisibilityState,
} from '@tanstack/react-table'
import { render, screen, within, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { expect, it, vi } from 'vitest'

import { DataTableViewOptions } from '@/components/data-table'

import { usageLogSchema, type UsageLog } from '../../data/schema'
import { useCommonLogsColumns } from '../columns/common-logs-columns'
import { useSeedanceLogsColumns } from '../columns/seedance-logs-columns'
import { useTaskLogsColumns } from '../columns/task-logs-columns'
import { UsageLogsMobileList } from '../usage-logs-mobile-card'
import { UsageLogsProvider, useUsageLogsContext } from '../usage-logs-provider'

const longName = 'enterprise-production-failover-2026-without-any-short-alias'
const log = usageLogSchema.parse({
  id: 1,
  user_id: 2,
  created_at: 1788840000,
  type: 2,
  content: '',
  model_name: longName,
  username: 'production-admin',
  channel: 372,
  channel_name: longName,
  token_name: 'backend-production-token',
  group: 'enterprise-production',
  quota: 123456789,
  use_time: 1.5,
  prompt_tokens: 1200,
  completion_tokens: 800,
  other: JSON.stringify({
    cache_tokens: 300,
    cache_creation_tokens_5m: 200,
    model_ratio: 1,
  }),
})

function Fixture(props: {
  admin?: boolean
  visibility?: VisibilityState
  logs?: UsageLog[]
  loading?: boolean
}) {
  const showAdminFields = props.admin ?? true
  const columns = useCommonLogsColumns(showAdminFields, showAdminFields, false)
  const context = useUsageLogsContext()
  const table = useReactTable({
    data: props.logs ?? [log],
    columns,
    getCoreRowModel: getCoreRowModel(),
    state: { columnVisibility: props.visibility ?? {} },
  })
  return (
    <>
      <button type='button' onClick={() => context.setSensitiveVisible(false)}>
        Hide sensitive data
      </button>
      <UsageLogsMobileList
        table={table}
        logCategory='common'
        isLoading={props.loading}
      />
    </>
  )
}

function renderLogs(props: Parameters<typeof Fixture>[0] = {}) {
  return render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <UsageLogsProvider>
        <Fixture {...props} />
      </UsageLogsProvider>
    </QueryClientProvider>
  )
}

const seedanceLog = {
  id: 9,
  user_id: 2,
  username: 'seedance-customer',
  group: 'default',
  token_id: 3,
  token_name: 'seedance-token',
  submit_time: 1788840000,
  finish_time: 1788840005,
  task_id: 'cgt-mobile-seedance',
  status: 'SUCCESS',
  model: 'doubao-seedance-2-0',
  resolution: '720p',
  duration: 5,
  group_ratio: 1,
  pre_consumed_quota: 100,
  actual_quota: 100,
  quota_delta: 0,
  total_tokens: 100,
  completion_tokens: 100,
}

function SeedanceFixture(props: { visibility?: VisibilityState }) {
  const columns = useSeedanceLogsColumns(true, true)
  const table = useReactTable({
    data: [seedanceLog],
    columns,
    state: { columnVisibility: props.visibility ?? {} },
    getCoreRowModel: getCoreRowModel(),
  })
  return <UsageLogsMobileList table={table} logCategory='seedance' />
}

const taskLog = {
  id: 10,
  user_id: 2,
  username: 'task-customer',
  platform: 'seedance',
  model: 'doubao-seedance-2-0',
  task_id: 'task-mobile-channel',
  request_id: 'request-mobile-channel',
  action: 'generate',
  channel_id: 17,
  channel_name: 'video-primary',
  quota: 100,
  submit_time: 1788840000,
  finish_time: 1788840005,
  status: 'SUCCESS',
}

function TaskFixture(props: { visibility?: VisibilityState }) {
  const columns = useTaskLogsColumns(true, true)
  const table = useReactTable({
    data: [taskLog],
    columns,
    state: { columnVisibility: props.visibility ?? {} },
    getCoreRowModel: getCoreRowModel(),
  })
  return <UsageLogsMobileList table={table} logCategory='task' />
}

function TaskVisibilityFixture() {
  const [columnVisibility, setColumnVisibility] = useState<VisibilityState>({})
  const columns = useTaskLogsColumns(true, true)
  const table = useReactTable({
    data: [taskLog],
    columns,
    state: { columnVisibility },
    onColumnVisibilityChange: setColumnVisibility,
    getCoreRowModel: getCoreRowModel(),
  })
  return (
    <>
      <DataTableViewOptions table={table} />
      <UsageLogsMobileList table={table} logCategory='task' />
    </>
  )
}

function SeedanceViewOptionsFixture() {
  const columns = useSeedanceLogsColumns(true, true)
  const table = useReactTable({
    data: [seedanceLog],
    columns,
    state: {
      columnOrder: [
        'username',
        'channel_id',
        'submit_time',
        'duration',
        'token_name',
        'model',
        'task_id',
        'type',
        'cost',
        'discount',
        'parameters',
        'details',
      ],
    },
    getCoreRowModel: getCoreRowModel(),
  })
  return <DataTableViewOptions table={table} useLeafColumnOrder />
}

it('opens long channel text on tap and copies the complete value', async () => {
  const user = userEvent.setup()
  const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
  renderLogs()
  await user.click(
    screen.getByRole('button', { name: `Channel: ${longName} #372` })
  )
  const dialog = await screen.findByRole('dialog', { name: 'Channel' })
  expect(within(dialog).getByText(`${longName} #372`)).toHaveClass(
    '[overflow-wrap:anywhere]'
  )
  await user.click(
    within(dialog).getByRole('button', { name: 'Copy to clipboard' })
  )
  expect(copy).toHaveBeenCalledWith(`${longName} #372`)
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(
    screen.getByRole('button', { name: `Channel: ${longName} #372` })
  ).toHaveFocus()
})

it('keeps the model compact and exposes its full value with keyboard input', async () => {
  const user = userEvent.setup()
  renderLogs()
  const button = screen.getByRole('button', { name: `Model: ${longName}` })
  expect(within(button).getByText(longName)).toHaveClass(
    'truncate',
    'whitespace-nowrap'
  )
  button.focus()
  await user.keyboard('{Enter}')
  expect(
    await screen.findByRole('dialog', { name: 'Model' })
  ).toHaveTextContent(longName)
})

it('hides sensitive names and disables full-text inspection when privacy is enabled', async () => {
  const user = userEvent.setup()
  renderLogs()
  await user.click(screen.getByRole('button', { name: 'Hide sensitive data' }))
  expect(screen.queryByText('production-admin')).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: /Channel:/ })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: /Token:/ })
  ).not.toBeInTheDocument()
})

it('respects hidden columns and omits admin fields in the self view', () => {
  renderLogs({
    admin: false,
    visibility: { token_name: false, model_name: false },
  })
  expect(
    screen.queryByRole('button', {
      name: /Channel:|User:|Token:|Group:|Model:/,
    })
  ).not.toBeInTheDocument()
  expect(screen.queryByText('enterprise-production')).not.toBeInTheDocument()
})

it('keeps input, output and cache quantities readable without empty metric cells', () => {
  renderLogs()
  expect(screen.getByText('Input')).toBeVisible()
  expect(screen.getByText('Output')).toBeVisible()
  expect(screen.getByText(/300/)).toBeVisible()
  expect(screen.getByText('Cache ↑ 200')).toBeVisible()
})

it('shows the established empty state when no logs exist', () => {
  renderLogs({ logs: [] })
  expect(screen.getByText('No Logs Found')).toBeVisible()
})

it.each([false, true])(
  'keeps timing in the right column for streaming=%s',
  (streaming) => {
    renderLogs({
      logs: [
        {
          ...log,
          is_stream: streaming,
          use_time: 58,
          other: JSON.stringify({ frt: 58000 }),
        },
      ],
    })
    const row = screen
      .getByRole('button', { name: /^Time:/ })
      .closest('[data-slot="log-time-and-timing"]')
    expect(row).toHaveClass('grid', 'grid-cols-2')
    expect(
      screen.getByRole('button', { name: /^Time:/ }).parentElement
    ).toHaveClass('flex-col', 'justify-between')
    expect(
      within(row as HTMLElement)
        .getByText('Duration')
        .closest('.col-start-2')
    ).not.toBeNull()
    if (streaming) {
      expect(within(row as HTMLElement).getByText('First token')).toBeVisible()
    }
  }
)

it('retains the user avatar and model badge in the mobile summary', () => {
  renderLogs()
  expect(screen.getByText('P')).toBeVisible()
  const modelButton = screen.getByRole('button', { name: `Model: ${longName}` })
  expect(modelButton.querySelector('[data-slot="status-badge"]')).not.toBeNull()
})

it('omits unused token and throughput placeholders for async jobs', () => {
  renderLogs({
    logs: [
      {
        ...log,
        prompt_tokens: 0,
        completion_tokens: 0,
        other: JSON.stringify({ is_task: true }),
      },
    ],
  })
  expect(screen.getByText('Async')).toBeVisible()
  expect(screen.queryByText('Input')).not.toBeInTheDocument()
  const timing = screen
    .getByRole('button', { name: /^Time:/ })
    .closest('[data-slot="log-time-and-timing"]')
  expect(within(timing as HTMLElement).queryByText('—')).not.toBeInTheDocument()
})

it('labels a task whose result was returned in the response as synchronous', () => {
  renderLogs({
    logs: [
      {
        ...log,
        prompt_tokens: 0,
        completion_tokens: 0,
        other: JSON.stringify({ is_task: true, task_sync: true }),
      },
    ],
  })
  expect(screen.getByText('Sync')).toBeVisible()
  expect(screen.queryByText('Async')).not.toBeInTheDocument()
})

it('shows mapped model names in full when inspecting a mobile model badge', async () => {
  const user = userEvent.setup()
  renderLogs({
    logs: [
      {
        ...log,
        other: JSON.stringify({
          is_model_mapped: true,
          upstream_model_name:
            'provider-production-mapped-model-with-a-long-name',
        }),
      },
    ],
  })
  await user.click(screen.getByRole('button', { name: `Model: ${longName}` }))
  const dialog = await screen.findByRole('dialog', { name: 'Model' })
  expect(within(dialog).getByText('Actual Model')).toBeVisible()
  expect(
    within(dialog).getByText(
      'provider-production-mapped-model-with-a-long-name'
    )
  ).toBeVisible()
})

it('shows loading placeholders without displaying stale log fields', () => {
  renderLogs({ loading: true })
  expect(screen.getByRole('status', { name: 'Loading' })).toHaveAttribute(
    'aria-busy',
    'true'
  )
  expect(
    screen.queryByRole('button', { name: /^Model:/ })
  ).not.toBeInTheDocument()
})

it('shows the Seedance user on mobile and removes it when the user column is hidden', () => {
  const { rerender } = render(
    <UsageLogsProvider>
      <SeedanceFixture />
    </UsageLogsProvider>
  )
  expect(screen.getByText('seedance-customer')).toBeVisible()

  rerender(
    <UsageLogsProvider>
      <SeedanceFixture visibility={{ username: false }} />
    </UsageLogsProvider>
  )
  expect(screen.queryByText('seedance-customer')).not.toBeInTheDocument()
})

it('shows the task channel on mobile and removes it when the channel column is hidden', () => {
  const { rerender } = render(
    <UsageLogsProvider>
      <TaskFixture />
    </UsageLogsProvider>
  )
  expect(screen.getByText('#17')).toBeVisible()
  expect(screen.getByText('video-primary')).toBeVisible()

  rerender(
    <UsageLogsProvider>
      <TaskFixture visibility={{ channel_id: false }} />
    </UsageLogsProvider>
  )
  expect(screen.queryByText('#17')).not.toBeInTheDocument()
  expect(screen.queryByText('video-primary')).not.toBeInTheDocument()
})

it('updates the task channel card when the mobile view menu toggles the column', async () => {
  const user = userEvent.setup()
  render(
    <UsageLogsProvider>
      <TaskVisibilityFixture />
    </UsageLogsProvider>
  )
  expect(screen.getByText('video-primary')).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'View' }))
  const channelOption = await screen.findByRole('menuitemcheckbox', {
    name: 'Channel',
  })
  await user.click(channelOption)
  expect(screen.queryByText('video-primary')).not.toBeInTheDocument()

  await user.click(channelOption)
  expect(screen.getByText('video-primary')).toBeVisible()
})

it('orders Seedance view options like the table columns', async () => {
  const user = userEvent.setup()
  render(
    <UsageLogsProvider>
      <SeedanceViewOptionsFixture />
    </UsageLogsProvider>
  )

  await user.click(screen.getByRole('button', { name: 'View' }))
  const options = await screen.findAllByRole('menuitemcheckbox')

  expect(options.map((option) => option.textContent?.trim())).toEqual([
    'User',
    'Channel',
    'Submit Time',
    'Token/Group',
    'Model',
    'Task ID',
    'Video Type',
    'Cost',
    'Discount',
  ])
})
