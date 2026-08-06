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
import { describe, test } from 'node:test'

import type { TFunction } from 'i18next'

import { formatImageBillingLogContent } from '../format'

const t = ((key: string, values?: Record<string, string | number>) =>
  key.replaceAll(/{{(\w+)}}/g, (_, name: string) =>
    String(values?.[name] ?? '')
  )) as TFunction

describe('image billing log content', () => {
  test('appends actual dimensions and large-tier settlement counts', () => {
    const content = formatImageBillingLogContent(
      'Size 2K, quality standard, count 1',
      {
        billing_mode: 'tiered_expr',
        image_billing: {
          input_count: 0,
          output_count: 1,
          large_output_count: 1,
          output_sizes: ['1584x2816'],
        },
      },
      t
    )

    assert.equal(
      content,
      'Size 2K, quality standard, count 1, Actual size: 1584×2816, Successful outputs: 1, Large-tier billing: 1'
    )
  })

  test('shows standard-tier and billable Seedream Pro input counts', () => {
    const expr =
      'tier("seedream_5_pro", fixed(max(in_img - 1, 0) * 0.02 + (out_img - out_img_large) * 0.3 + out_img_large * 0.6))'
    const content = formatImageBillingLogContent(
      'Generated 1',
      {
        billing_mode: 'tiered_expr',
        expr_b64: Buffer.from(expr).toString('base64'),
        image_billing: {
          input_count: 3,
          output_count: 1,
          large_output_count: 0,
          output_sizes: ['2048x1024'],
        },
      },
      t
    )

    assert.equal(
      content,
      'Generated 1, Actual size: 2048×1024, Input images: 3 (billed: 2), Successful outputs: 1, Standard-tier billing: 1'
    )
  })

  test('keeps legacy logs unchanged when image billing metadata is absent', () => {
    assert.equal(
      formatImageBillingLogContent('Generated 1', {}, t),
      'Generated 1'
    )
  })
})
