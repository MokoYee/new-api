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
import { after, test } from 'node:test'

import { Window } from 'happy-dom'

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
const { act } = await import('react')
const { createRoot } = await import('react-dom/client')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { flexRender, getCoreRowModel, useReactTable } =
  await import('@tanstack/react-table')
const { useSeedanceLogsColumns } =
  await import('../columns/seedance-logs-columns')
const { UsageLogsProvider } = await import('../usage-logs-provider')

const i18n = createInstance()
await i18n
  .use(initReactI18next)
  .init({ lng: 'en', resources: { en: { translation: {} } } })

test('builds task-level billing columns without a separate upstream task ID column', async () => {
  const columnIds: string[] = []
  const getColumnId = (column: {
    id?: string
    accessorKey?: string | number
  }) => column.id || String(column.accessorKey || '')
  function Preview() {
    const columns = useSeedanceLogsColumns(false, false)
    columnIds.splice(
      0,
      columnIds.length,
      ...columns.map((column) => getColumnId(column))
    )
    const table = useReactTable({
      data: [
        {
          id: 1,
          user_id: 1,
          group: 'default',
          token_id: 1,
          token_name: 'test',
          submit_time: 100,
          finish_time: 200,
          task_id: 'system-task',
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
        },
      ],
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
  assert.equal(columnIds.includes('discount'), false)
  assert.equal(columnIds[0], 'submit_time')

  function AdminPreview() {
    const columns = useSeedanceLogsColumns(true, true)
    columnIds.splice(
      0,
      columnIds.length,
      ...columns.map((column) => getColumnId(column))
    )
    return null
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
  assert.equal(columnIds[0], 'submit_time')
  assert.equal(columnIds[1], 'channel_id')
  assert.equal(columnIds.includes('upstream_task_id'), false)
  await act(async () => root.unmount())
  container.remove()
})

after(() => domWindow.close())
