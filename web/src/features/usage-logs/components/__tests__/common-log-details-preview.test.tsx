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

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { Window } from 'happy-dom'
import { afterAll, test } from 'vitest'

import type { UsageLog } from '../../data/schema'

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
const { useCommonLogsColumns } = await import('../columns/common-logs-columns')

const i18n = createInstance()
await i18n.use(initReactI18next).init({ lng: 'en', resources: {} })

function ColumnPreview(props: { log: UsageLog; columnId: string }) {
  const columns = useCommonLogsColumns(false)
  const table = useReactTable({
    data: [props.log],
    columns,
    getCoreRowModel: getCoreRowModel(),
  })
  const detailsCell = table
    .getRowModel()
    .rows[0]?.getVisibleCells()
    .find((cell) => cell.column.id === props.columnId)

  if (!detailsCell) return null
  return flexRender(detailsCell.column.columnDef.cell, detailsCell.getContext())
}

function DetailsPreview(props: { log: UsageLog }) {
  return <ColumnPreview log={props.log} columnId='content' />
}

test('keeps task settlement amounts out of the log list preview', async () => {
  const container = document.createElement('div')
  document.body.append(container)
  const root = createRoot(container)
  const log: UsageLog = {
    id: 1,
    user_id: 7,
    created_at: 1,
    type: 2,
    content: 'seedance task settled',
    username: '',
    token_name: '',
    model_name: 'doubao-seedance-2-5',
    quota: 9000,
    prompt_tokens: 0,
    completion_tokens: 0,
    use_time: 0,
    is_stream: false,
    channel: 0,
    channel_name: '',
    token_id: 0,
    group: '',
    ip: '',
    other: JSON.stringify({
      task_id: 'task-1',
      pre_consumed_quota: 16_913,
      actual_quota: 9_000,
    }),
    request_id: 'request-1',
    upstream_request_id: '',
  }

  await act(async () => {
    root.render(
      <QueryClientProvider
        client={
          new QueryClient({ defaultOptions: { queries: { retry: false } } })
        }
      >
        <I18nextProvider i18n={i18n}>
          <DetailsPreview log={log} />
        </I18nextProvider>
      </QueryClientProvider>
    )
  })

  assert.equal(container.textContent?.includes('seedance task settled'), true)
  assert.equal(container.textContent?.includes('Pre-consumed'), false)
  assert.equal(container.textContent?.includes('Actual cost'), false)

  const detailsButton = container.querySelector<HTMLButtonElement>('button')
  assert.ok(detailsButton)
  await act(async () => detailsButton.click())

  assert.equal(document.body.textContent?.includes('Task settlement'), true)
  assert.equal(document.body.textContent?.includes('Pre-consumed'), true)
  assert.equal(document.body.textContent?.includes('Actual cost'), true)

  await act(async () => root.unmount())
  container.remove()
})

test('keeps the original type label in time and shows task billing in details', async () => {
  const container = document.createElement('div')
  document.body.append(container)
  const root = createRoot(container)
  const log: UsageLog = {
    id: 2,
    user_id: 7,
    created_at: 1,
    type: 2,
    content: 'seedance task submitted',
    username: '',
    token_name: '',
    model_name: 'doubao-seedance-2-0',
    quota: 14_000,
    prompt_tokens: 0,
    completion_tokens: 0,
    use_time: 0,
    is_stream: false,
    channel: 0,
    channel_name: '',
    token_id: 0,
    group: '',
    ip: '',
    other: JSON.stringify({ is_task: true, task_id: 'task-2' }),
    request_id: 'request-2',
    upstream_request_id: '',
  }

  await act(async () => {
    root.render(
      <QueryClientProvider
        client={
          new QueryClient({ defaultOptions: { queries: { retry: false } } })
        }
      >
        <I18nextProvider i18n={i18n}>
          <ColumnPreview log={log} columnId='created_at' />
          <ColumnPreview log={log} columnId='content' />
        </I18nextProvider>
      </QueryClientProvider>
    )
  })

  assert.equal(container.textContent?.includes('Consume'), true)
  assert.equal(container.textContent?.includes('Pre-consumed quota'), true)

  await act(async () => root.unmount())
  container.remove()
})

afterAll(() => {
  domWindow.close()
})
