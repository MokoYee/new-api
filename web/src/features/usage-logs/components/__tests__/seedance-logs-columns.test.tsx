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
import assert from 'node:assert/strict'

import { Window } from 'happy-dom'
import { afterAll, test } from 'vitest'

import type { SeedanceTaskLog } from '../../types'

const domWindow = new Window()
for (const key of [
  'window',
  'document',
  'navigator',
  'HTMLElement',
  'SVGElement',
  'Node',
  'Element',
  'customElements',
] as const) {
  Object.defineProperty(globalThis, key, {
    configurable: true,
    value: domWindow[key],
  })
}
Object.defineProperty(globalThis, 'matchMedia', {
  configurable: true,
  value: domWindow.matchMedia.bind(domWindow),
})
;(
  globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
).IS_REACT_ACT_ENVIRONMENT = true

const { createInstance } = await import('i18next')
const { act, useEffect } = await import('react')
const { createRoot } = await import('react-dom/client')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { flexRender, getCoreRowModel, useReactTable } =
  await import('@tanstack/react-table')
const { getSeedanceDetailsPreview, useSeedanceLogsColumns } =
  await import('../columns/seedance-logs-columns')
const { SeedanceLogsStats } = await import('../seedance-logs-stats')
const { UsageLogsProvider, useUsageLogsContext } =
  await import('../usage-logs-provider')

const i18n = createInstance()
await i18n
  .use(initReactI18next)
  .init({ lng: 'en', resources: { en: { translation: {} } } })

test('builds task-level billing columns without a separate upstream task ID column', async () => {
  const columnIds: string[] = []
  let modelColumnSize: number | undefined
  let modelColumnMaxSize: number | undefined
  let taskIdColumnMinSize: number | undefined
  let taskIdColumnSize: number | undefined
  let taskIdColumnMaxSize: number | undefined
  const getColumnId = (column: {
    id?: string
    accessorKey?: string | number
  }) => column.id || String(column.accessorKey || '')
  const taskLog = {
    id: 1,
    user_id: 1,
    group: 'default',
    token_id: 1,
    token_name: 'test',
    submit_time: 100,
    finish_time: 200,
    task_id: 'system-task',
    upstream_task_id: 'upstream-task',
    status: 'SUCCESS',
    model: 'doubao-seedance-2-0',
    resolution: '720p',
    duration: 5,
    model_price: 46,
    group_ratio: 0.8,
    pre_consumed_quota: 4600000,
    actual_quota: 2000000,
    quota_delta: -2600000,
    total_tokens: 108900,
    completion_tokens: 108900,
    input_has_video: true,
  }
  function Preview() {
    const columns = useSeedanceLogsColumns(false, false)
    const modelColumn = columns.find(
      (column) => getColumnId(column) === 'model'
    )
    const taskIdColumn = columns.find(
      (column) => getColumnId(column) === 'task_id'
    )
    modelColumnSize = modelColumn?.size
    modelColumnMaxSize = modelColumn?.maxSize
    taskIdColumnMinSize = taskIdColumn?.minSize
    taskIdColumnSize = taskIdColumn?.size
    taskIdColumnMaxSize = taskIdColumn?.maxSize
    columnIds.splice(
      0,
      columnIds.length,
      ...columns.map((column) => getColumnId(column))
    )
    const table = useReactTable({
      data: [taskLog],
      columns,
      getCoreRowModel: getCoreRowModel(),
    })
    return table
      .getRowModel()
      .rows[0]?.getVisibleCells()
      .map((cell) => (
        <span key={cell.column.id}>
          {flexRender(cell.column.columnDef.cell, cell.getContext())}
        </span>
      ))
  }

  const container = document.createElement('div')
  document.body.append(container)
  const root = createRoot(container)
  await act(async () => {
    root.render(
      <I18nextProvider i18n={i18n}>
        <UsageLogsProvider>
          <Preview />
        </UsageLogsProvider>
      </I18nextProvider>
    )
  })
  assert.equal(columnIds.includes('upstream_task_id'), false)
  assert.equal(columnIds.includes('cost'), true)
  assert.equal(columnIds.includes('parameters'), true)
  assert.equal(columnIds.includes('token_name'), true)
  assert.equal(columnIds.includes('group'), false)
  assert.equal(columnIds.includes('discount'), true)
  assert.equal(columnIds.includes('usage'), false)
  assert.equal(columnIds[0], 'submit_time')
  assert.equal(modelColumnSize, undefined)
  assert.equal(modelColumnMaxSize, undefined)
  assert.equal(taskIdColumnMinSize, 240)
  assert.equal(taskIdColumnSize, 330)
  assert.equal(taskIdColumnMaxSize, 380)
  const taskIdBadge = container.querySelector(
    '[title="Click to copy: system-task"]'
  )
  assert.ok(taskIdBadge)
  assert.equal(taskIdBadge.parentElement?.classList.contains('w-full'), true)
  assert.equal(
    taskIdBadge.parentElement?.classList.contains('overflow-hidden'),
    true
  )
  assert.equal(taskIdBadge.classList.contains('!w-full'), false)
  assert.equal(
    taskIdBadge.firstElementChild?.classList.contains('truncate'),
    true
  )

  function AdminPreview() {
    const columns = useSeedanceLogsColumns(true, true)
    columnIds.splice(
      0,
      columnIds.length,
      ...columns.map((column) => getColumnId(column))
    )
    const table = useReactTable({
      data: [taskLog],
      columns,
      getCoreRowModel: getCoreRowModel(),
    })
    const taskIdCell = table
      .getRowModel()
      .rows[0]?.getVisibleCells()
      .find((cell) => cell.column.id === 'task_id')
    const parametersCell = table
      .getRowModel()
      .rows[0]?.getVisibleCells()
      .find((cell) => cell.column.id === 'parameters')
    return (
      <>
        {taskIdCell
          ? flexRender(
              taskIdCell.column.columnDef.cell,
              taskIdCell.getContext()
            )
          : null}
        {parametersCell
          ? flexRender(
              parametersCell.column.columnDef.cell,
              parametersCell.getContext()
            )
          : null}
      </>
    )
  }
  await act(async () => {
    root.render(
      <I18nextProvider i18n={i18n}>
        <UsageLogsProvider>
          <AdminPreview />
        </UsageLogsProvider>
      </I18nextProvider>
    )
  })
  assert.equal(columnIds[0], 'username')
  assert.equal(columnIds[1], 'channel_id')
  assert.equal(columnIds[2], 'submit_time')
  assert.equal(columnIds[3], 'duration')
  assert.equal(columnIds[4], 'token_name')
  assert.ok(columnIds.indexOf('model') < columnIds.indexOf('task_id'))
  assert.equal(columnIds.at(-1), 'details')
  assert.equal(columnIds.includes('upstream_task_id'), false)
  const upstreamTaskBadge = container.querySelector(
    '[title="Click to copy: upstream-task"]'
  )
  assert.ok(upstreamTaskBadge)
  assert.equal(upstreamTaskBadge.classList.contains('border'), true)
  assert.equal(upstreamTaskBadge.classList.contains('!w-full'), false)
  assert.equal(upstreamTaskBadge.classList.contains('bg-amber-500/10'), false)
  assert.equal(upstreamTaskBadge.classList.contains('!text-amber-600'), true)

  function HideSeedanceInternalDetails() {
    const { setSeedanceInternalDetailsVisible } = useUsageLogsContext()
    useEffect(
      () => setSeedanceInternalDetailsVisible(false),
      [setSeedanceInternalDetailsVisible]
    )
    return <AdminPreview />
  }
  await act(async () => {
    root.render(
      <I18nextProvider i18n={i18n}>
        <UsageLogsProvider>
          <HideSeedanceInternalDetails />
        </UsageLogsProvider>
      </I18nextProvider>
    )
  })
  assert.equal(
    container.querySelector('[title="Click to copy: system-task"]') != null,
    true
  )
  assert.equal(
    container.querySelector('[title="Click to copy: upstream-task"]'),
    null
  )
  assert.equal(columnIds.includes('channel_id'), false)
  const videoInputBadge = container.querySelector('[title="Video Input"]')
  assert.ok(videoInputBadge)
  assert.equal(videoInputBadge.classList.contains('border'), true)
  assert.equal(videoInputBadge.classList.contains('bg-amber-500/10'), false)
  assert.equal(videoInputBadge.classList.contains('!text-amber-600'), true)
  await act(async () => root.unmount())
  container.remove()
})

test('uses result, failure, or status text for the shared details column', () => {
  assert.deepEqual(
    getSeedanceDetailsPreview(
      { status: 'SUCCESS', result_url: 'https://example.com/video.mp4' },
      'Success',
      'View details'
    ),
    { text: 'View details', kind: 'result' }
  )
  assert.deepEqual(
    getSeedanceDetailsPreview(
      {
        status: 'FAILURE',
        result_url: '  ',
        fail_reason: 'asset processing failed',
      },
      'Failed',
      'View details'
    ),
    { text: 'asset processing failed', kind: 'failure' }
  )
  assert.deepEqual(
    getSeedanceDetailsPreview(
      { status: 'IN_PROGRESS', result_url: undefined, fail_reason: undefined },
      'In Progress',
      'View details'
    ),
    { text: 'In Progress', kind: 'status' }
  )
})

test('exposes final cost and discount as hideable Seedance columns', async () => {
  let hideableColumnIds: string[] = []
  const taskLog: SeedanceTaskLog = {
    id: 2,
    user_id: 1,
    group: 'default',
    token_id: 1,
    token_name: 'test',
    submit_time: 100,
    finish_time: 200,
    task_id: 'system-task',
    status: 'SUCCESS',
    model: 'doubao-seedance-2-0',
    actual_quota: 2000000,
    group_ratio: 0.8,
    pre_consumed_quota: 2000000,
    total_tokens: 108900,
    completion_tokens: 108900,
  }

  function Preview() {
    const columns = useSeedanceLogsColumns(false, false)
    const table = useReactTable({
      data: [taskLog],
      columns,
      getCoreRowModel: getCoreRowModel(),
    })
    hideableColumnIds = table
      .getAllColumns()
      .filter(
        (column) => 'accessorFn' in column.columnDef && column.getCanHide()
      )
      .map((column) => column.id)
    return null
  }

  const container = document.createElement('div')
  document.body.append(container)
  const root = createRoot(container)
  await act(async () => {
    root.render(
      <I18nextProvider i18n={i18n}>
        <UsageLogsProvider>
          <Preview />
        </UsageLogsProvider>
      </I18nextProvider>
    )
  })

  assert.equal(hideableColumnIds.includes('cost'), true)
  assert.equal(hideableColumnIds.includes('discount'), true)
  assert.equal(hideableColumnIds.includes('model_price'), false)
  assert.equal(hideableColumnIds.includes('tokens'), false)
  await act(async () => root.unmount())
  container.remove()
})

test('keeps the user column hideable for admin and managed Seedance views', async () => {
  const taskLog: SeedanceTaskLog = {
    id: 3,
    user_id: 1,
    username: 'customer',
    group: 'default',
    token_id: 1,
    token_name: 'test',
    submit_time: 100,
    task_id: 'system-task',
    status: 'SUCCESS',
    model: 'doubao-seedance-2-0',
    group_ratio: 1,
    pre_consumed_quota: 100,
    total_tokens: 100,
    completion_tokens: 100,
  }
  const columnIds: string[][] = []

  function Preview(props: { admin: boolean; user: boolean }) {
    const columns = useSeedanceLogsColumns(props.admin, props.user)
    const table = useReactTable({
      data: [taskLog],
      columns,
      getCoreRowModel: getCoreRowModel(),
    })
    columnIds.push(
      table
        .getAllColumns()
        .filter((column) => column.getCanHide())
        .map((column) => column.id)
    )
    return null
  }

  const container = document.createElement('div')
  document.body.append(container)
  const root = createRoot(container)
  await act(async () => {
    root.render(
      <I18nextProvider i18n={i18n}>
        <UsageLogsProvider>
          <Preview admin user />
        </UsageLogsProvider>
      </I18nextProvider>
    )
  })
  await act(async () => {
    root.render(
      <I18nextProvider i18n={i18n}>
        <UsageLogsProvider>
          <Preview admin={false} user />
        </UsageLogsProvider>
      </I18nextProvider>
    )
  })

  assert.equal(columnIds[0]?.includes('username'), true)
  assert.equal(columnIds[1]?.includes('username'), true)
  await act(async () => root.unmount())
  container.remove()
})

test('renders the Seedance total token count without thousands separators', async () => {
  const container = document.createElement('div')
  document.body.append(container)
  const root = createRoot(container)

  await act(async () => {
    root.render(
      <I18nextProvider i18n={i18n}>
        <UsageLogsProvider>
          <SeedanceLogsStats
            summary={{
              total_count: 1,
              success_count: 1,
              failure_count: 0,
              total_quota: 0,
              total_tokens: 1234567,
              total_pre_consume: 0,
            }}
          />
        </UsageLogsProvider>
      </I18nextProvider>
    )
  })

  assert.equal(container.textContent?.includes('1234567'), true)
  assert.equal(container.textContent?.includes('1,234,567'), false)
  await act(async () => root.unmount())
  container.remove()
})

afterAll(() => domWindow.close())
