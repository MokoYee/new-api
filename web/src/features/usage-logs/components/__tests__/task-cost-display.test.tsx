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
import { afterAll, describe, test } from 'vitest'

import { Window } from 'happy-dom'
import type React from 'react'

import type { TaskLog } from '../../types'

const domWindow = new Window()
const domGlobals = [
  'window',
  'document',
  'navigator',
  'HTMLElement',
  'SVGElement',
  'Node',
  'Element',
  'customElements',
  'Event',
  'CustomEvent',
  'MutationObserver',
  'requestAnimationFrame',
  'cancelAnimationFrame',
  'getComputedStyle',
] as const

for (const key of domGlobals) {
  Object.defineProperty(globalThis, key, {
    configurable: true,
    value: domWindow[key],
  })
}
Object.defineProperty(globalThis, 'matchMedia', {
  configurable: true,
  value: domWindow.matchMedia.bind(domWindow),
})

const reactTestGlobals = globalThis as typeof globalThis & {
  IS_REACT_ACT_ENVIRONMENT?: boolean
}
reactTestGlobals.IS_REACT_ACT_ENVIRONMENT = true

const { act } = await import('react')
const { createRoot } = await import('react-dom/client')
const { createInstance } = await import('i18next')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { flexRender, getCoreRowModel, useReactTable } =
  await import('@tanstack/react-table')
const { TASK_STATUS } = await import('../../constants')
const { useTaskLogsColumns } = await import('../columns/task-logs-columns')
const { ModelBadge } = await import('../model-badge')
const { TaskCostDisplay } = await import('../task-cost-display')
const { UsageLogsMobileList } = await import('../usage-logs-mobile-card')
const { formatLogQuota } = await import('@/lib/format')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: {
    en: {
      translation: {
        Cost: 'Cost',
        Model: 'Model',
        'Pre-consumed': 'Pre-consumed',
      },
    },
  },
})

type RenderedNode = {
  container: HTMLDivElement
  root: ReturnType<typeof createRoot>
}

async function renderNode(node: React.ReactNode): Promise<RenderedNode> {
  const container = document.createElement('div')
  document.body.append(container)
  const root = createRoot(container)

  await act(async () => {
    root.render(<I18nextProvider i18n={i18n}>{node}</I18nextProvider>)
  })

  return { container, root }
}

async function unmountNode(rendered: RenderedNode) {
  await act(async () => rendered.root.unmount())
  rendered.container.remove()
}

function TaskColumnIds(props: { isAdmin: boolean }) {
  const columns = useTaskLogsColumns(props.isAdmin)
  const columnIds = columns.map((column) => {
    if ('accessorKey' in column) return String(column.accessorKey)
    return String(column.id)
  })

  return <output>{columnIds.join(',')}</output>
}

function TaskMobileList(props: { task: TaskLog }) {
  const columns = useTaskLogsColumns(false)
  const table = useReactTable({
    data: [props.task],
    columns,
    getCoreRowModel: getCoreRowModel(),
  })

  return <UsageLogsMobileList table={table} logCategory='task' />
}

function TaskAdminChannelCell(props: { task: TaskLog }) {
  const columns = useTaskLogsColumns(true)
  const table = useReactTable({
    data: [props.task],
    columns,
    getCoreRowModel: getCoreRowModel(),
  })
  const channelCell = table
    .getRowModel()
    .rows[0]?.getVisibleCells()
    .find((cell) => cell.column.id === 'channel_id')

  if (!channelCell) return null
  return flexRender(channelCell.column.columnDef.cell, channelCell.getContext())
}

function TaskRequestIdCell(props: { task: TaskLog; isAdmin: boolean }) {
  const columns = useTaskLogsColumns(props.isAdmin)
  const table = useReactTable({
    data: [props.task],
    columns,
    getCoreRowModel: getCoreRowModel(),
  })
  const requestCell = table
    .getRowModel()
    .rows[0]?.getVisibleCells()
    .find((cell) => cell.column.id === 'request_id')

  if (!requestCell) return null
  return flexRender(requestCell.column.columnDef.cell, requestCell.getContext())
}

function TaskRequestIdColumnSizing() {
  const columns = useTaskLogsColumns(false)
  const requestIdColumn = columns.find(
    (column) => 'accessorKey' in column && column.accessorKey === 'request_id'
  )

  return (
    <output>{`${requestIdColumn?.minSize},${requestIdColumn?.size},${requestIdColumn?.maxSize}`}</output>
  )
}

function TaskIdCell(props: { task: TaskLog; isAdmin: boolean }) {
  const columns = useTaskLogsColumns(props.isAdmin)
  const table = useReactTable({
    data: [props.task],
    columns,
    getCoreRowModel: getCoreRowModel(),
  })
  const taskIdCell = table
    .getRowModel()
    .rows[0]?.getVisibleCells()
    .find((cell) => cell.column.id === 'task_id')

  if (!taskIdCell) return null
  return flexRender(taskIdCell.column.columnDef.cell, taskIdCell.getContext())
}

function TaskModelCell(props: { task: TaskLog; isAdmin: boolean }) {
  const columns = useTaskLogsColumns(props.isAdmin)
  const table = useReactTable({
    data: [props.task],
    columns,
    getCoreRowModel: getCoreRowModel(),
  })
  const modelCell = table
    .getRowModel()
    .rows[0]?.getVisibleCells()
    .find((cell) => cell.column.id === 'model')

  if (!modelCell) return null
  return flexRender(modelCell.column.columnDef.cell, modelCell.getContext())
}

function TaskModelColumnSizing() {
  const columns = useTaskLogsColumns(false)
  const modelColumn = columns.find(
    (column) => 'accessorKey' in column && column.accessorKey === 'model'
  )

  return <output>{`${modelColumn?.size},${modelColumn?.maxSize}`}</output>
}

function taskLog(overrides: Partial<TaskLog> = {}): TaskLog {
  return {
    id: 1,
    user_id: 7,
    platform: 'seedance',
    model: 'dreamina-seedance-2-0',
    task_id: 'task_public',
    request_id: 'req_public',
    action: 'generate',
    channel_id: 11,
    quota: 12500,
    submit_time: 1,
    status: TASK_STATUS.IN_PROGRESS,
    ...overrides,
  }
}

describe('task log cost display', () => {
  afterAll(() => {
    domWindow.close()
  })

  test('shows the running-task pre-consume state as an inline icon', async () => {
    const rendered = await renderNode(
      <TaskCostDisplay quota={12500} status={TASK_STATUS.IN_PROGRESS} />
    )

    assert.equal(
      rendered.container.textContent?.includes(formatLogQuota(12500)),
      true
    )
    assert.equal(
      rendered.container.textContent?.includes('Pre-consumed'),
      false
    )
    assert.ok(rendered.container.querySelector('[aria-label="Pre-consumed"]'))

    await unmountNode(rendered)
  })

  test('shows the settled amount without a pre-consumed label for terminal tasks', async () => {
    const rendered = await renderNode(
      <TaskCostDisplay quota={9000} status={TASK_STATUS.SUCCESS} />
    )

    assert.equal(
      rendered.container.textContent?.includes(formatLogQuota(9000)),
      true
    )
    assert.equal(
      rendered.container.textContent?.includes('Pre-consumed'),
      false
    )

    await unmountNode(rendered)
  })

  test('places model before request ID and cost before duration in both views', async () => {
    for (const isAdmin of [false, true]) {
      const rendered = await renderNode(<TaskColumnIds isAdmin={isAdmin} />)
      const columnIds = rendered.container.textContent?.split(',') ?? []

      assert.ok(columnIds.indexOf('model') < columnIds.indexOf('request_id'))
      assert.ok(columnIds.indexOf('quota') < columnIds.indexOf('duration'))
      assert.ok(columnIds.indexOf('quota') < columnIds.indexOf('status'))
      assert.equal(columnIds.includes('upstream_task_id'), false)

      await unmountNode(rendered)
    }
  })

  test('shows a long request ID in an expanded stable column', async () => {
    const sizing = await renderNode(<TaskRequestIdColumnSizing />)
    assert.equal(sizing.container.textContent, '300,330,420')
    await unmountNode(sizing)

    const rendered = await renderNode(
      <TaskRequestIdCell
        isAdmin={false}
        task={taskLog({ request_id: 'request-id-with-a-long-value' })}
      />
    )

    const badge = rendered.container.querySelector('[data-slot="status-badge"]')
    assert.ok(badge)
    assert.equal(badge?.classList.contains('max-w-none'), true)

    await unmountNode(rendered)
  })

  test('shows upstream task ID inside task ID only for administrators', async () => {
    const task = taskLog({ upstream_task_id: 'task_upstream_private' })

    const user = await renderNode(<TaskIdCell isAdmin={false} task={task} />)
    assert.equal(
      user.container.textContent?.includes('task_upstream_private'),
      false
    )
    await unmountNode(user)

    const admin = await renderNode(<TaskIdCell isAdmin task={task} />)
    assert.equal(admin.container.textContent?.includes('Upstream'), true)
    assert.equal(
      admin.container.textContent?.includes('task_upstream_private'),
      true
    )
    await unmountNode(admin)
  })

  test('bounds the model column while keeping long model names truncatable', async () => {
    const sizing = await renderNode(<TaskModelColumnSizing />)
    assert.equal(sizing.container.textContent, '250,280')
    await unmountNode(sizing)

    const rendered = await renderNode(
      <TaskModelCell
        isAdmin={false}
        task={taskLog({
          model: 'doubao-seedance-2-0-mini-260615',
        })}
      />
    )

    const container = rendered.container.firstElementChild
    const badge = rendered.container.querySelector('[data-slot="status-badge"]')
    assert.ok(container)
    assert.equal(container?.classList.contains('max-w-[280px]'), true)
    assert.ok(badge)
    assert.equal(badge?.classList.contains('max-w-full'), true)

    await unmountNode(rendered)
  })

  test('shows the Doubao icon for domestic and global Seedance model IDs', async () => {
    for (const modelName of [
      'doubao-seedance-2-0-260128',
      'dreamina-seedance-2-0',
    ]) {
      const rendered = await renderNode(<ModelBadge modelName={modelName} />)

      assert.ok(rendered.container.querySelector('[aria-label="Doubao"]'))

      await unmountNode(rendered)
    }
  })

  test('shows model and pre-consumed cost in the mobile task summary', async () => {
    const rendered = await renderNode(<TaskMobileList task={taskLog()} />)

    assert.equal(rendered.container.textContent?.includes('Model'), true)
    assert.equal(
      rendered.container.textContent?.includes('dreamina-seedance-2-0'),
      true
    )
    assert.equal(rendered.container.textContent?.includes('Cost'), true)
    assert.equal(
      rendered.container.textContent?.includes(formatLogQuota(12500)),
      true
    )
    assert.equal(
      rendered.container.textContent?.includes('Pre-consumed'),
      false
    )
    assert.ok(rendered.container.querySelector('[aria-label="Pre-consumed"]'))

    await unmountNode(rendered)
  })

  test('shows the channel name below its ID for administrators', async () => {
    const rendered = await renderNode(
      <TaskAdminChannelCell
        task={taskLog({ channel_id: 11, channel_name: 'video-primary' })}
      />
    )

    assert.equal(rendered.container.textContent?.includes('#11'), true)
    assert.equal(
      rendered.container.textContent?.includes('video-primary'),
      true
    )

    await unmountNode(rendered)
  })
})
