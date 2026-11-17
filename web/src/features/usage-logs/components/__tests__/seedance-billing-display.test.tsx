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
import {
  getCoreRowModel,
  useReactTable,
  flexRender,
} from '@tanstack/react-table'
import { render, screen, within } from '@testing-library/react'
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
  resolution: '720p',
  duration: 5,
  input_has_video: false,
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
        .filter((cell) =>
          ['model_price', 'cost', 'discount', 'tokens'].includes(cell.column.id)
        )
        .map((cell) => (
          <div key={cell.column.id} role='group' aria-label={cell.column.id}>
            {flexRender(cell.column.columnDef.cell, cell.getContext())}
          </div>
        ))}
    </>
  )
}

test.each([
  {
    name: 'legacy conditional tokens',
    expr: 'c <= 200000 ? tier("standard", c * 46) : c > 200000 ? tier("long", c * 60) : p * 0 + c * 0',
    tier: 'standard',
    price: '$46',
  },
  {
    name: 'video input matrix',
    expr: 'param("input_has_video") == true ? tier("with_video", c * 28) : tier("without_video", c * 46)',
    tier: 'without_video',
    price: '$46',
  },
  {
    name: 'Seedance 2.5 parenthesized matrix with full decimal coefficients',
    expr: 'param("resolution") == "4k" ? (param("input_has_video") == true ? tier("4k_video_input", c * 2.7941176470588235) : tier("4k_image_text_input", c * 4.558823529411765)) : param("resolution") == "1080p" ? (param("input_has_video") == true ? tier("1080p_video_input", c * 6.764705882352941) : tier("1080p_image_text_input", c * 11.323529411764707)) : (param("input_has_video") == true ? tier("480p_720p_video_input", c * 6.176470588235294) : tier("480p_720p_image_text_input", c * 10.294117647058824))',
    tier: '480p_720p_image_text_input',
    price: '$10.2941',
  },
  {
    name: 'per second pricing',
    expr: 'param("resolution") == "720p" ? tier("720p", fixed(param("duration") * 0.08)) : tier("other", fixed(param("duration") * 0.16))',
    tier: '720p',
    price: '$0.08/s',
  },
])(
  '$name preserves stored amounts, discount and tokens',
  ({ expr, tier, price }) => {
    render(
      <UsageLogsProvider>
        <BillingCells
          log={{ ...baseLog, expr_b64: btoa(expr), matched_tier: tier }}
        />
      </UsageLogsProvider>
    )
    expect(
      screen.getByRole('group', { name: 'model_price' })
    ).toHaveTextContent(price)
    expect(screen.getByRole('group', { name: 'cost' })).toHaveTextContent(
      'Reserved: $4'
    )
    expect(screen.getByRole('group', { name: 'cost' })).toHaveTextContent(
      'Actual Charge: $2'
    )
    expect(screen.getByRole('group', { name: 'cost' })).toHaveTextContent(
      'Settlement Refund: -$2'
    )
    expect(screen.getByRole('group', { name: 'discount' })).toHaveTextContent(
      '0.80x'
    )
    expect(screen.getByRole('group', { name: 'tokens' })).toHaveTextContent(
      '108900'
    )
  }
)

test.each([
  {
    name: 'refund',
    actual: 1000000,
    delta: -1000000,
    lines: ['Reserved: $4', 'Settlement Refund: -$2', 'Actual Charge: $2'],
  },
  {
    name: 'surcharge',
    actual: 3000000,
    delta: 1000000,
    lines: ['Reserved: $4', 'Settlement Surcharge: +$2', 'Actual Charge: $6'],
  },
  {
    name: 'no adjustment',
    actual: 2000000,
    delta: 0,
    lines: ['Reserved: $4', 'Settlement Difference: $0', 'Actual Charge: $4'],
  },
])('$name places the settlement adjustment before the final charge', (item) => {
  render(
    <UsageLogsProvider>
      <BillingCells
        log={{ ...baseLog, actual_quota: item.actual, quota_delta: item.delta }}
      />
    </UsageLogsProvider>
  )
  const cost = screen.getByRole('group', { name: 'cost' })
  const lines = within(cost).getAllByText(
    /^(Reserved|Settlement Refund|Settlement Surcharge|Settlement Difference|Actual Charge):/
  )
  expect(lines.map((line) => line.textContent)).toEqual(item.lines)
  expect(lines[2]).toHaveClass('font-semibold', 'text-sm')
  expect(lines[1]).not.toHaveClass('font-semibold')
})

test('failed and refunded tasks do not show a successful charge', () => {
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
  const cost = screen.getByRole('group', { name: 'cost' })
  expect(cost).toHaveTextContent('Reserved: $4')
  expect(cost).toHaveTextContent('Settlement Refund: -$4')
  expect(cost).not.toHaveTextContent('Actual Charge')
})

test.each([
  {
    name: 'Wan uses duration usage when tokens are unavailable',
    log: {
      type: 'wan',
      total_tokens: 0,
      usage_total_seconds: 6,
      usage_output_seconds: 6,
    },
    expected: ['Total 6s', 'Output 6s'],
  },
  {
    name: 'MiniMax uses input and output usage when tokens are unavailable',
    log: {
      type: 'minimax',
      total_tokens: 0,
      usage_input_seconds: 3,
      usage_output_seconds: 4,
      usage_input_images: 4,
      usage_input_audio_seconds: 12,
    },
    expected: ['Input 3s', 'Output 4s', '4 Images', 'Audio 12s'],
  },
  {
    name: 'zero total and output usage remain visible without empty input metrics',
    log: {
      type: 'wan',
      total_tokens: 0,
      usage_total_seconds: 0,
      usage_output_seconds: 0,
      usage_input_seconds: 0,
      usage_input_images: 0,
      usage_input_audio_seconds: 0,
    },
    expected: ['Total 0s', 'Output 0s'],
  },
  {
    name: 'a single usage metric is displayed without separators',
    log: { type: 'minimax', total_tokens: 0, usage_output_seconds: 4 },
    expected: ['Output 4s'],
  },
])('$name', ({ log, expected }) => {
  render(
    <UsageLogsProvider>
      <BillingCells log={{ ...baseLog, ...log }} />
    </UsageLogsProvider>
  )
  const usage = screen.getByRole('group', { name: 'tokens' })
  const lines = within(usage).getAllByText(
    /^(Total|Input|Output|Audio) \d+s$|^\d+ Images$/
  )
  expect(lines.map((line) => line.textContent)).toEqual(expected)
  expect(lines[0].parentElement).toHaveClass('flex', 'flex-col')
  expect(usage).not.toHaveTextContent('·')
})

test.each([
  { type: 'wan', total_tokens: 0, expected: '-' },
  {
    type: 'minimax',
    total_tokens: 42,
    usage_output_seconds: 4,
    expected: '42',
  },
  { type: 'seedance', total_tokens: 0, usage_output_seconds: 4, expected: '-' },
])(
  'preserves the token and empty usage display for $type ($total_tokens tokens)',
  ({ expected, ...log }) => {
    render(
      <UsageLogsProvider>
        <BillingCells log={{ ...baseLog, ...log }} />
      </UsageLogsProvider>
    )
    expect(screen.getByRole('group', { name: 'tokens' })).toHaveTextContent(
      expected
    )
  }
)
