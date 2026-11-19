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

import { describe, expect, test } from 'vitest'

import {
  evalExprLocally,
  generateExprFromPerSecondVideoPricingConfig,
  generateExprFromSeedreamPricingConfig,
  generateExprFromVisualConfig,
  generateExprFromVideoPricingConfig,
  tryParseVideoPricingConfig,
  tryParsePerSecondVideoPricingConfig,
  tryParseSeedreamPricingConfig,
  tryParseVisualConfig,
  type ExtraTokenValues,
} from './tier-expr.ts'

const standardVideoExpr =
  'param("resolution") == "4k" ? (param("input_has_video") == true ? tier("4k_video", c * 2.4) : tier("4k", c * 4)) : param("resolution") == "1080p" ? (param("input_has_video") == true ? tier("1080p_video", c * 4.7) : tier("1080p", c * 7.7)) : param("input_has_video") == true ? tier("480p_720p_video", c * 4.3) : tier("480p_720p", c * 7)'

const seedance25VideoExpr =
  'param("resolution") == "4k" ? (param("input_has_video") == true ? tier("4k_video_input", c * 2.7941176470588235) : tier("4k_image_text_input", c * 4.558823529411765)) : param("resolution") == "1080p" ? (param("input_has_video") == true ? tier("1080p_video_input", c * 6.764705882352941) : tier("1080p_image_text_input", c * 11.323529411764707)) : (param("input_has_video") == true ? tier("480p_720p_video_input", c * 6.176470588235294) : tier("480p_720p_image_text_input", c * 10.294117647058824))'

const emptyExtraTokens: ExtraTokenValues = {
  cacheReadTokens: 0,
  cacheCreateTokens: 0,
  cacheCreate1hTokens: 0,
  cacheCreate12hTokens: 0,
  imageTokens: 0,
  imageOutputTokens: 0,
  audioInputTokens: 0,
  audioOutputTokens: 0,
}

const wan27PerSecondExpr =
  'param("resolution") == "720p" ? tier("720p", fixed(param("duration") * 0.6)) : tier("1080p", fixed(param("duration") * 1))'
const wan3PerSecondExpr =
  'param("resolution") == "480p" ? tier("480p", fixed(param("duration") * 0.3)) : param("resolution") == "720p" ? tier("720p", fixed(param("duration") * 0.6)) : tier("1080p", fixed(param("duration") * 1))'

describe('per-second video pricing expressions', () => {
  test('round-trips the Wan 2.7 resolution matrix', () => {
    const config = tryParsePerSecondVideoPricingConfig(wan27PerSecondExpr)

    assert.ok(config)
    assert.deepEqual(config.rows, [
      { resolution: '720p', tier: '720p', pricePerSecond: 0.6 },
      { resolution: '1080p', tier: '1080p', pricePerSecond: 1 },
    ])
    assert.equal(
      generateExprFromPerSecondVideoPricingConfig(config),
      wan27PerSecondExpr
    )
  })

  test('parses versioned expressions and previews boundary durations', () => {
    assert.ok(tryParsePerSecondVideoPricingConfig(`v1:${wan27PerSecondExpr}`))

    const cases = [
      {
        params: { resolution: '720p', duration: 2 },
        expectedCost: 1_200_000,
        expectedTier: '720p',
      },
      {
        params: { resolution: '1080p', duration: 15 },
        expectedCost: 15_000_000,
        expectedTier: '1080p',
      },
    ]
    for (const testCase of cases) {
      const result = evalExprLocally(
        wan27PerSecondExpr,
        0,
        0,
        emptyExtraTokens,
        testCase.params
      )
      assert.equal(result.error, null)
      assert.equal(result.cost, testCase.expectedCost)
      assert.equal(result.matchedTier, testCase.expectedTier)
    }
  })

  test('round-trips the Wan 3.x three-resolution matrix', () => {
    const config = tryParsePerSecondVideoPricingConfig(wan3PerSecondExpr)

    assert.ok(config)
    assert.deepEqual(config.rows, [
      { resolution: '480p', tier: '480p', pricePerSecond: 0.3 },
      { resolution: '720p', tier: '720p', pricePerSecond: 0.6 },
      { resolution: '1080p', tier: '1080p', pricePerSecond: 1 },
    ])
    assert.equal(
      generateExprFromPerSecondVideoPricingConfig(config),
      wan3PerSecondExpr
    )
  })
})

describe('Seedream per-image pricing expressions', () => {
  test('round-trips the Pro price matrix and evaluates the free first input image', () => {
    const expression =
      'tier("seedream_5_pro", fixed(max(in_img - 1, 0) * 0.02 + (out_img - out_img_large) * 0.3 + out_img_large * 0.6))'
    const config = tryParseSeedreamPricingConfig(expression)

    assert.ok(config)
    assert.equal(config.variant, 'pro')
    assert.equal(generateExprFromSeedreamPricingConfig(config), expression)

    const result = evalExprLocally(
      expression,
      0,
      0,
      emptyExtraTokens,
      {},
      {
        inputImages: 3,
        outputImages: 2,
        largeOutputImages: 1,
      }
    )
    assert.equal(result.error, null)
    assert.equal(result.cost, 940_000)
    assert.equal(result.matchedTier, 'seedream_5_pro')
  })

  test('round-trips and evaluates Lite output-image pricing', () => {
    const expression = 'tier("seedream_5_lite", fixed(out_img * 0.22))'
    const config = tryParseSeedreamPricingConfig(expression)

    assert.ok(config)
    assert.equal(config.variant, 'lite')
    assert.equal(generateExprFromSeedreamPricingConfig(config), expression)

    const result = evalExprLocally(
      expression,
      0,
      0,
      emptyExtraTokens,
      {},
      {
        inputImages: 0,
        outputImages: 4,
        largeOutputImages: 0,
      }
    )
    assert.equal(result.error, null)
    assert.equal(result.cost, 880_000)
  })

  test('recognizes Pro layer-decomposition pricing branches', () => {
    const expression =
      'param("layer_decomposition") == true ? tier("seedream_5_pro_layer", fixed(max(in_img - 1, 0) * 0.0029411764705882353 + (out_img - out_img_large) * 0.022058823529411765 + out_img_large * 0.04411764705882353)) : tier("seedream_5_pro_generation", fixed(max(in_img - 1, 0) * 0.0029411764705882353 + (out_img - out_img_large) * 0.04411764705882353 + out_img_large * 0.08823529411764706))'
    const config = tryParseSeedreamPricingConfig(expression)

    assert.deepEqual(config, {
      variant: 'pro',
      inputImagePrice: 0.0029411764705882353,
      outputImagePrice: 0.04411764705882353,
      largeOutputImagePrice: 0.08823529411764706,
      layerDecomposition: {
        inputImagePrice: 0.0029411764705882353,
        outputImagePrice: Number('0.022058823529411765'),
        largeOutputImagePrice: 0.04411764705882353,
      },
    })
    assert.deepEqual(
      tryParseSeedreamPricingConfig(
        generateExprFromSeedreamPricingConfig(config)
      ),
      config
    )
    assert.deepEqual(
      tryParseSeedreamPricingConfig(
        `v1:(${expression.replaceAll(' ? ', ' ?\n').replaceAll(' : ', '\n: ')})`
      ),
      config
    )
    assert.equal(
      tryParseSeedreamPricingConfig(
        expression.replace('layer_decomposition', 'unknown_mode')
      ),
      null
    )
    assert.equal(
      tryParseSeedreamPricingConfig(expression.replace('== true', '!= true')),
      null
    )
    assert.equal(
      tryParseSeedreamPricingConfig(
        expression.replace('0.022058823529411765', '-0.01')
      ),
      null
    )
    assert.equal(
      tryParseSeedreamPricingConfig(`(${expression}) + fixed(1)`),
      null
    )
  })

  test('evaluates a versioned Seedream expression without a frontend syntax error', () => {
    const result = evalExprLocally(
      'v1:tier("seedream_5_lite", fixed(out_img * 0.22))',
      0,
      0,
      emptyExtraTokens,
      {},
      {
        inputImages: 0,
        outputImages: 1,
        largeOutputImages: 0,
      }
    )

    assert.equal(result.error, null)
    assert.equal(result.cost, 220_000)
    assert.equal(result.matchedTier, 'seedream_5_lite')
  })
})

describe('video parameter pricing expressions', () => {
  test.each([
    [
      'rounded decimal',
      2.7941176470588234,
      'param("input_has_video") == true ? tier("video", c * 2.7941176470588235) : tier("image", c * 3.5)',
    ],
    [
      'scientific notation',
      2.1,
      'param("input_has_video") == true ? tier("video", c * 2.1e0) : tier("image", c * 3.5000)',
    ],
  ] as const)(
    'recognizes %s without changing its prices',
    (_name, unitCost, expression) => {
      const config = tryParseVideoPricingConfig(expression)

      expect(config?.rows).toEqual([
        {
          resolution: null,
          withVideoTier: 'video',
          withoutVideoTier: 'image',
          withVideoUnitCost: unitCost,
          withoutVideoUnitCost: 3.5,
        },
      ])
    }
  )

  test('recognizes a parenthesized fallback without decimal normalization', () => {
    const expression = `${standardVideoExpr.replace(': param("input_has_video")', ': (param("input_has_video")')})`
    expect(tryParseVideoPricingConfig(expression)).toEqual(
      tryParseVideoPricingConfig(standardVideoExpr)
    )
  })

  test('preserves all Seedance 2.5 resolution prices when the fallback is parenthesized', () => {
    const config = tryParseVideoPricingConfig(seedance25VideoExpr)
    expect(config).not.toBeNull()
    expect(config?.rows.map((row) => row.resolution)).toEqual([
      '4k',
      '1080p',
      null,
    ])

    const regenerated = generateExprFromVideoPricingConfig(config)
    const cases = [
      // 原式尾数为 35 的系数与尾数为 34 的写法对应同一个双精度浮点数。
      ['4k', 2.7941176470588234, 4.558823529411765, '4k'],
      ['1080p', 6.764705882352941, 11.323529411764707, '1080p'],
      ['720p', 6.176470588235294, 10.294117647058824, '480p_720p'],
      ['480p', 6.176470588235294, 10.294117647058824, '480p_720p'],
    ] as const
    for (const [resolution, withVideo, withoutVideo, tier] of cases) {
      for (const inputHasVideo of [true, false]) {
        const params = { resolution, input_has_video: inputHasVideo }
        const result = evalExprLocally(
          seedance25VideoExpr,
          0,
          100,
          emptyExtraTokens,
          params
        )
        expect(result.error).toBeNull()
        expect(result.cost).toBe(
          100 * (inputHasVideo ? withVideo : withoutVideo)
        )
        expect(result.matchedTier).toBe(
          `${tier}_${inputHasVideo ? 'video_input' : 'image_text_input'}`
        )
        expect(
          evalExprLocally(regenerated, 0, 100, emptyExtraTokens, params)
        ).toEqual(result)
      }
    }
  })

  test.each([
    `(${seedance25VideoExpr}) + c * 1`,
    seedance25VideoExpr.replace(
      'c * 2.7941176470588235',
      'c * 2.7941176470588235 + 1'
    ),
    seedance25VideoExpr.replace(
      '"input_has_video") == true',
      '"input_has_video") == false'
    ),
  ])(
    'keeps expressions outside the video matrix contract on the general pricing path',
    (expression) => {
      expect(tryParseVideoPricingConfig(expression)).toBeNull()
    }
  )

  test('round-trips the standard resolution and video-input price matrix', () => {
    const config = tryParseVideoPricingConfig(standardVideoExpr)

    assert.ok(config)
    assert.equal(config.rows.length, 3)
    assert.equal(generateExprFromVideoPricingConfig(config), standardVideoExpr)
  })

  test('preserves the existing Seedance 2.0 expression and every configured price', () => {
    const expression =
      'param("resolution") == "4k" ? (param("input_has_video") == true ? tier("4k_video", c * 2.353) : tier("4k", c * 3.824)) : param("resolution") == "1080p" ? (param("input_has_video") == true ? tier("1080p_video", c * 4.559) : tier("1080p", c * 7.5)) : param("input_has_video") == true ? tier("480p_720p_video", c * 4.118) : tier("480p_720p", c * 6.765)'
    const config = tryParseVideoPricingConfig(expression)

    expect(
      config?.rows.map((row) => [
        row.withVideoUnitCost,
        row.withoutVideoUnitCost,
      ])
    ).toEqual([
      [2.353, 3.824],
      [4.559, 7.5],
      [4.118, 6.765],
    ])
    expect(generateExprFromVideoPricingConfig(config)).toBe(expression)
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

describe('time-aware pricing expressions', () => {
  test('evaluates backend-compatible time functions in the local preview', () => {
    const expression =
      'hour("Asia/Shanghai") >= 0 && minute("Asia/Shanghai") >= 0 && weekday("Asia/Shanghai") >= 0 && month("Asia/Shanghai") >= 1 && day("Asia/Shanghai") >= 1 ? tier("time_aware", p * 2) : tier("unreachable", c * 3)'

    const result = evalExprLocally(expression, 10, 20, emptyExtraTokens)

    assert.equal(result.error, null)
    assert.equal(result.matchedTier, 'time_aware')
    assert.equal(result.cost, 20)
  })

  test('falls back to UTC for an invalid time zone', () => {
    const result = evalExprLocally(
      'hour("Invalid/Zone") >= 0 ? tier("fallback", p) : tier("unreachable", c)',
      10,
      20,
      emptyExtraTokens
    )

    assert.equal(result.error, null)
    assert.equal(result.matchedTier, 'fallback')
    assert.equal(result.cost, 10)
  })
})
