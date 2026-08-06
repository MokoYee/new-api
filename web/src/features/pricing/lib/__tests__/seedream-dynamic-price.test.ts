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

import type { PricingModel } from '../../types.ts'
import { buildRequestRuleExpr, combineBillingExpr } from '../billing-expr.ts'
import { getDynamicPricingSummary } from '../dynamic-price.ts'
import {
  generateExprFromPerSecondVideoPricingConfig,
  generateExprFromSeedreamPricingConfig,
  tryParseSeedreamPricingConfig,
} from '../tier-expr.ts'

function createDynamicModel(billingExpr: string): PricingModel {
  return {
    id: 1,
    model_name: 'doubao-seedream-5-0-pro',
    quota_type: 0,
    model_ratio: 0,
    completion_ratio: 0,
    enable_groups: ['default'],
    billing_mode: 'tiered_expr',
    billing_expr: billingExpr,
  }
}

describe('Seedream public dynamic pricing', () => {
  test('recognizes the Pro visual-editor expression as per-image pricing', () => {
    const expression = generateExprFromSeedreamPricingConfig({
      variant: 'pro',
      inputImagePrice: 0.02,
      outputImagePrice: 0.3,
      largeOutputImagePrice: 0.6,
    })

    const summary = getDynamicPricingSummary(createDynamicModel(expression), {
      tokenUnit: 'M',
      groupRatioMultiplier: 1,
    })

    assert.ok(summary)
    assert.equal(summary.isSpecialExpression, false)
    assert.equal(summary.pricingUnit, 'image')
    assert.deepEqual(
      summary.entries.map((entry) => [entry.field, entry.value, entry.unit]),
      [
        ['outputImagePrice', 0.3, 'image'],
        ['largeOutputImagePrice', 0.6, 'image'],
        ['inputImagePrice', 0.02, 'image'],
      ]
    )
  })

  test('keeps the Lite expression parseable with version and request rules', () => {
    const expression = generateExprFromSeedreamPricingConfig({
      variant: 'lite',
      outputImagePrice: 0.22,
    })
    const requestRules = buildRequestRuleExpr([
      {
        conditions: [
          {
            source: 'param',
            path: 'quality',
            mode: 'eq',
            value: 'high',
          },
        ],
        multiplier: '1.2',
      },
    ])
    const combinedExpression = `v1:${combineBillingExpr(expression, requestRules)}`

    assert.deepEqual(tryParseSeedreamPricingConfig(combinedExpression), {
      variant: 'lite',
      outputImagePrice: 0.22,
    })

    const summary = getDynamicPricingSummary(
      createDynamicModel(combinedExpression),
      {
        tokenUnit: 'M',
        groupRatioMultiplier: 1,
      }
    )
    assert.ok(summary)
    assert.equal(summary.isSpecialExpression, false)
    assert.equal(summary.hasRequestRules, true)
    assert.equal(summary.entries[0]?.value, 0.22)
  })

  test('keeps standard token expressions on token-unit pricing', () => {
    const summary = getDynamicPricingSummary(
      createDynamicModel('tier("base", p * 1 + c * 2)'),
      {
        tokenUnit: 'M',
        groupRatioMultiplier: 1,
      }
    )

    assert.ok(summary)
    assert.equal(summary.isSpecialExpression, false)
    assert.equal(summary.pricingUnit, 'token')
    assert.deepEqual(
      summary.primaryEntries.map((entry) => [entry.field, entry.value]),
      [
        ['inputPrice', 1],
        ['outputPrice', 2],
      ]
    )
  })
})

describe('per-second video public dynamic pricing', () => {
  test('recognizes the Wan 2.7 matrix as per-second pricing', () => {
    const expression = generateExprFromPerSecondVideoPricingConfig({
      rows: [
        { resolution: '720p', tier: '720p', pricePerSecond: 0.6 },
        { resolution: '1080p', tier: '1080p', pricePerSecond: 1 },
      ],
    })

    const summary = getDynamicPricingSummary(createDynamicModel(expression), {
      tokenUnit: 'M',
      groupRatioMultiplier: 1,
    })

    assert.ok(summary)
    assert.equal(summary.isSpecialExpression, false)
    assert.equal(summary.pricingUnit, 'second')
    assert.deepEqual(
      summary.entries.map((entry) => [entry.label, entry.value, entry.unit]),
      [
        ['720p', 0.6, 'second'],
        ['1080p', 1, 'second'],
      ]
    )
  })
})
