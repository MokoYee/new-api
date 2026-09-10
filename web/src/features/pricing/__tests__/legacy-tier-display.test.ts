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
import { describe, expect, test } from 'vitest'

import { getTieredBillingSummary } from '@/features/usage-logs/lib/format'
import { parseTiersFromExpr } from '../lib/billing-expr'

const legacyExpression =
  'len <= 272000 ? tier("standard", p * 2 + c * 12 + cr * 0.2 + cc * 2.5) : len > 272000 ? tier("long_context", p * 4 + c * 18 + cr * 0.4 + cc * 5) : p * 0 + c * 0'

describe('rc23 tier expression display', () => {
  test('preserves named tier prices and the unlabelled linear fallback', () => {
    expect(parseTiersFromExpr(legacyExpression)).toEqual([
      { label: 'standard', conditions: [{ var: 'len', op: '<=', value: 272000 }], inputPrice: 2, outputPrice: 12, cacheReadPrice: 0.2, cacheCreatePrice: 2.5 },
      { label: 'long_context', conditions: [{ var: 'len', op: '>', value: 272000 }], inputPrice: 4, outputPrice: 18, cacheReadPrice: 0.4, cacheCreatePrice: 5 },
      { label: '', conditions: [], inputPrice: 0, outputPrice: 0 },
    ])
  })

  test.each([
    ['standard', 2, 12],
    ['long_context', 4, 18],
  ])('shows recorded %s prices from the historical log snapshot', (label, input, output) => {
    const summary = getTieredBillingSummary({
      billing_mode: 'tiered_expr',
      expr_b64: btoa(legacyExpression),
      matched_tier: String(label),
    })
    expect(summary?.tier.label).toBe(label)
    expect(summary?.priceEntries).toEqual([
      { field: 'inputPrice', shortLabel: 'Input', price: input },
      { field: 'outputPrice', shortLabel: 'Output', price: output },
    ])
  })

  test.each([
    'len <= 10 ? tier("base", p * 2 + c * 12) : p * 4 + c * 18',
    'v1:(len <= 10 ? tier("base", p * 2 + c * 12) : (p * 4 + c * 18))',
  ])('supports a nonzero linear fallback in %s', (expression) => {
    expect(parseTiersFromExpr(expression).at(-1)).toEqual({ label: '', conditions: [], inputPrice: 4, outputPrice: 18 })
  })

  test.each([
    'len <= 10 ? tier("base", p * 2 + c * 12) : max(p * 4, 100)',
    'len <= 10 ? tier("base", p * 2 + c * 12)',
    'len <= 10 ? tier("base", p * 2 + c * 12) :',
    'tier("base", p * 2 + c * 12) * 3',
    'len <= 10 ? tier("base", p * 2 + c * 12) : p * 1e999',
    'len <= 10 ? tier("base", p * 2 + c * 12) : p * 4 + p * 2',
  ])('does not infer prices from an unsupported or incomplete expression %s', (expression) => {
    expect(parseTiersFromExpr(expression)).toEqual([])
  })
})
