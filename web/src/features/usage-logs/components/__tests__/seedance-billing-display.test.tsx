/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import {
  getCoreRowModel,
  useReactTable,
  flexRender,
} from '@tanstack/react-table'
import { render, screen } from '@testing-library/react'
import { expect, test } from 'vitest'

import type { SeedanceTaskLog } from '../../types'
import { useSeedanceLogsColumns } from '../columns/seedance-logs-columns'
import { UsageLogsProvider } from '../usage-logs-provider'

const baseLog: SeedanceTaskLog = {
  id: 1,
  user_id: 1,
  token_id: 1,
  token_name: 'customer',
  group: 'default',
  submit_time: 100,
  task_id: 'cgt-public',
  model: 'customer-seedance',
  status: 'SUCCESS',
  group_ratio: 0.8,
  pre_consumed_quota: 2000000,
  actual_quota: 1000000,
  quota_delta: -1000000,
  completion_tokens: 108900,
  total_tokens: 108900,
}

function BillingCells(props: { log: SeedanceTaskLog }) {
  const table = useReactTable({
    data: [props.log],
    columns: useSeedanceLogsColumns(false, false),
    getCoreRowModel: getCoreRowModel(),
  })
  return (
    <>
      {table
        .getRowModel()
        .rows[0].getVisibleCells()
        .filter((cell) => ['cost', 'discount'].includes(cell.column.id))
        .map((cell) => (
          <div key={cell.column.id} role='group' aria-label={cell.column.id}>
            {flexRender(cell.column.columnDef.cell, cell.getContext())}
          </div>
        ))}
    </>
  )
}

test('shows only the final actual charge in the cost column', () => {
  render(
    <UsageLogsProvider>
      <BillingCells log={baseLog} />
    </UsageLogsProvider>
  )

  expect(screen.getByRole('group', { name: 'cost' })).toHaveTextContent('$2')
  expect(screen.getByRole('group', { name: 'cost' })).not.toHaveTextContent(
    'Reserved'
  )
  expect(screen.getByRole('group', { name: 'cost' })).not.toHaveTextContent(
    'Settlement'
  )
  expect(screen.getByRole('group', { name: 'discount' })).toHaveTextContent(
    '0.80x'
  )
})

test('shows a zero final charge for a failed task without billing details', () => {
  render(
    <UsageLogsProvider>
      <BillingCells
        log={{
          ...baseLog,
          status: 'FAILURE',
          actual_quota: 0,
          quota_delta: -2000000,
        }}
      />
    </UsageLogsProvider>
  )

  expect(screen.getByRole('group', { name: 'cost' })).toHaveTextContent('$0')
})

test('shows a dash when the final charge is not settled yet', () => {
  render(
    <UsageLogsProvider>
      <BillingCells log={{ ...baseLog, actual_quota: undefined }} />
    </UsageLogsProvider>
  )

  expect(screen.getByRole('group', { name: 'cost' })).toHaveTextContent('-')
})
