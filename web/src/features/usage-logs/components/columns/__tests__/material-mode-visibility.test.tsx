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

const domWindow = new Window()
const domGlobals = [
  'window',
  'document',
  'navigator',
  'HTMLElement',
  'SVGElement',
  'Node',
  'Element',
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
const { useMaterialLogsColumns } = await import('../material-logs-columns')
const { UsageLogsProvider } = await import('../../usage-logs-provider')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

function MaterialColumnIds() {
  const columns = useMaterialLogsColumns()
  const columnIds = columns.map((column) => {
    if ('accessorKey' in column) return String(column.accessorKey)
    return String(column.id)
  })

  return <output>{columnIds.join(',')}</output>
}

function MaterialChannelPreview() {
  const columns = useMaterialLogsColumns()
  const table = useReactTable({
    data: [
      {
        request_id: 'req-ambiguous',
        created_at: 1,
        user_id: 1,
        token_id: 1,
        channel_id: 0,
        channel_name: 'DX Seedance, Ark Seedance',
        action: 'CreateAsset',
        method: 'POST',
        path: '/api/v3/',
        status_code: 409,
        outcome: 'failure' as const,
        duration_ms: 1,
      },
    ],
    columns,
    getCoreRowModel: getCoreRowModel(),
  })
  const channelCell = table
    .getRowModel()
    .rows[0]
    ?.getVisibleCells()
    .find((cell) => cell.column.id === 'channel_id')
  return channelCell
    ? flexRender(channelCell.column.columnDef.cell, channelCell.getContext())
    : null
}

describe('material log mode visibility', () => {
  afterAll(() => {
    domWindow.close()
  })

  test('does not expose the retired protocol mode as a log column', async () => {
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)

    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <MaterialColumnIds />
        </I18nextProvider>
      )
    })

    const columnIds = container.textContent?.split(',') ?? []
    assert.equal(columnIds.includes('mode'), false)

    await act(async () => root.unmount())
    container.remove()
  })

  test('shows candidate channel names when no channel was selected', async () => {
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)

    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <UsageLogsProvider>
            <MaterialChannelPreview />
          </UsageLogsProvider>
        </I18nextProvider>
      )
    })

    assert.match(container.textContent ?? '', /DX Seedance, Ark Seedance/)
    assert.equal(container.textContent?.includes('-'), false)

    await act(async () => root.unmount())
    container.remove()
  })
})
