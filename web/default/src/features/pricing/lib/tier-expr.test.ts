import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import {
  evalExprLocally,
  generateExprFromVisualConfig,
  generateExprFromVideoPricingConfig,
  tryParseVideoPricingConfig,
  tryParseVisualConfig,
  type ExtraTokenValues,
} from './tier-expr.ts'

const standardVideoExpr =
  'param("resolution") == "4k" ? (param("input_has_video") == true ? tier("4k_video", c * 2.4) : tier("4k", c * 4)) : param("resolution") == "1080p" ? (param("input_has_video") == true ? tier("1080p_video", c * 4.7) : tier("1080p", c * 7.7)) : param("input_has_video") == true ? tier("480p_720p_video", c * 4.3) : tier("480p_720p", c * 7)'

const emptyExtraTokens: ExtraTokenValues = {
  cacheReadTokens: 0,
  cacheCreateTokens: 0,
  cacheCreate1hTokens: 0,
  imageTokens: 0,
  imageOutputTokens: 0,
  audioInputTokens: 0,
  audioOutputTokens: 0,
}

describe('video parameter pricing expressions', () => {
  test('round-trips the standard resolution and video-input price matrix', () => {
    const config = tryParseVideoPricingConfig(standardVideoExpr)

    assert.ok(config)
    assert.equal(config.rows.length, 3)
    assert.equal(generateExprFromVideoPricingConfig(config), standardVideoExpr)
  })

  test('evaluates resolution and video-input parameters locally', () => {
    const cases = [
      {
        params: { resolution: '720p', input_has_video: false },
        expectedCost: 700,
        expectedTier: '480p_720p',
      },
      {
        params: { resolution: '1080p', input_has_video: true },
        expectedCost: 470,
        expectedTier: '1080p_video',
      },
      {
        params: { resolution: '4k', input_has_video: false },
        expectedCost: 400,
        expectedTier: '4k',
      },
    ]

    for (const testCase of cases) {
      const result = evalExprLocally(
        standardVideoExpr,
        0,
        100,
        emptyExtraTokens,
        testCase.params
      )
      assert.equal(result.error, null)
      assert.equal(result.cost, testCase.expectedCost)
      assert.equal(result.matchedTier, testCase.expectedTier)
    }
  })

  test('parses video-input-only pricing used by fast and mini models', () => {
    const expression =
      'param("input_has_video") == true ? tier("video_input", c * 2.1) : tier("image_text_input", c * 3.5)'
    const config = tryParseVideoPricingConfig(expression)

    assert.ok(config)
    assert.equal(config.rows.length, 1)
    assert.equal(config.rows[0].resolution, null)
    assert.equal(generateExprFromVideoPricingConfig(config), expression)
  })

  test('keeps traditional token tiers on the existing visual editor path', () => {
    const expression =
      'len <= 200000 ? tier("standard", p * 3 + c * 15) : tier("long", p * 6 + c * 22.5)'

    assert.equal(tryParseVideoPricingConfig(expression), null)
    assert.ok(tryParseVisualConfig(expression))
  })
})

describe('token tier pricing expressions', () => {
  test('round-trips an explicit condition on the final tier', () => {
    const expression =
      'len <= 272000 ? tier("standard", p * 3 + c * 15) : len > 272000 ? tier("long_context", p * 6 + c * 22.5) : p * 0 + c * 0'
    const config = tryParseVisualConfig(expression)

    assert.ok(config)
    assert.deepEqual(config.tiers[1].conditions, [
      { var: 'len', op: '>', value: 272000 },
    ])
    assert.equal(generateExprFromVisualConfig(config), expression)
  })

  test('keeps an unconditional final tier as the fallback', () => {
    const expression =
      'len <= 272000 ? tier("standard", p * 3 + c * 15) : tier("long_context", p * 6 + c * 22.5)'
    const config = tryParseVisualConfig(expression)

    assert.ok(config)
    assert.deepEqual(config.tiers[1].conditions, [])
    assert.equal(generateExprFromVisualConfig(config), expression)
  })
})
