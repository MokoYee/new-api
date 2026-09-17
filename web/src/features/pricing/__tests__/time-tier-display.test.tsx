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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen } from '@testing-library/react'
import i18next from 'i18next'
import { afterEach, expect, it, vi } from 'vitest'

import zhTW from '@/i18n/locales/zh-TW.json'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'

import { DynamicPricingBreakdown } from '../components/dynamic-pricing-breakdown'
import { ModelCard } from '../components/model-card'
import { ModelDetailsContent } from '../components/model-details'
import { ModelPriceCell } from '../components/model-price-cell'
import { parseTiersFromExpr } from '../lib/billing-expr'
import { getDynamicPricingSummary } from '../lib/dynamic-price'
import { tryParseVisualConfig } from '../lib/tier-expr'
import { timeTierConditionText } from '../lib/time-tier-display'
import type { PricingModel } from '../types'

vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))

const condition =
  '(weekday("Asia/Shanghai") >= 1 && weekday("Asia/Shanghai") <= 5) && ((hour("Asia/Shanghai") >= 9 && hour("Asia/Shanghai") < 12) || (hour("Asia/Shanghai") >= 14 && hour("Asia/Shanghai") < 18))'
const expression = `${condition} ? tier("peak", p * 0.294117647059 + cr * 0.005882352941 + c * 1.176470588235) : tier("off_peak", p * 0.147058823529 + cr * 0.002941176471 + c * 0.588235294118)`
const model: PricingModel = {
  id: 1,
  model_name: 'time-priced-model',
  quota_type: 0,
  model_ratio: 1,
  completion_ratio: 1,
  enable_groups: ['default'],
  billing_mode: 'tiered_expr',
  billing_expr: expression,
}

afterEach(async () => {
  cleanup()
  vi.restoreAllMocks()
  await i18next.changeLanguage('en')
  i18next.removeResourceBundle('zhCN', 'translation')
  i18next.removeResourceBundle('zhTW', 'translation')
})

it('reads both time-tier prices without changing the saved expression or enabling a lossy editor', () => {
  for (const input of [expression, `v1:(${expression})`]) {
    const summary = getDynamicPricingSummary(
      { ...model, billing_expr: input },
      { tokenUnit: 'M' }
    )
    expect(summary?.isSpecialExpression).toBe(false)
    expect(
      parseTiersFromExpr(input).map((tier) => [
        tier.label,
        tier.inputPrice,
        tier.outputPrice,
        tier.cacheReadPrice,
      ])
    ).toEqual([
      ['peak', 0.294117647059, 1.176470588235, 0.005882352941],
      ['off_peak', 0.147058823529, 0.588235294118, 0.002941176471],
    ])
    expect(
      summary?.primaryEntries.every((entry) => Boolean(entry.formattedRange))
    ).toBe(true)
    expect(tryParseVisualConfig(input)).toBeNull()
  }
})

it.each([
  `hour("Asia/Shanghai") >= 21 || hour("Asia/Shanghai") < 6`,
  `weekday("UTC") == 0 || weekday("UTC") == 6`,
  `hour("UTC") >= 0 && hour("UTC") < 24`,
])('shows two complete tiers for time condition %s', (input) => {
  expect(
    parseTiersFromExpr(`${input} ? tier("a", p * 2) : tier("b", p * 1)`)
  ).toHaveLength(2)
})

it.each([
  `hour("UTC") > 25`,
  `weekday("UTC") == 8`,
  `weekday("UTC") < 7`,
  `hour("Invalid/Zone") < 12`,
  `hour("UTC") < 12 ||`,
  `hour("UTC") < 12 && param("premium") == true`,
])(
  'keeps unsupported time conditions hidden instead of guessing prices: %s',
  (input) => {
    expect(
      parseTiersFromExpr(`${input} ? tier("a", p * 2) : tier("b", p * 1)`)
    ).toEqual([])
  }
)

it.each([
  'hour("UTC") < 12 ? tier("a", p * 2) : tier("b", max(p * 1, 0.1))',
  'hour("UTC") < 12 ? tier("a", p * 2 + cr * 0.1) : tier("b", p * 1)',
  'hour("UTC") < 12 ? tier("a", p * 2) : tier("b", p * 1) * 2',
  'hour("UTC") < 12 ? tier("a", p * 2)',
])(
  'does not summarize partial or semantically different time prices: %s',
  (input) => {
    expect(parseTiersFromExpr(input)).toEqual([])
  }
)

it('preserves overnight OR and mixed boolean grouping in readable conditions', () => {
  for (const [input, expected] of [
    [
      'hour("UTC") >= 21 || hour("UTC") < 6',
      'Hour ≥ 21:00 (UTC) or Hour < 06:00 (UTC)',
    ],
    [
      'weekday("UTC") == 1 && (hour("UTC") < 12 || hour("UTC") >= 14)',
      'Weekday = Monday (UTC) and (Hour < 12:00 (UTC) or Hour ≥ 14:00 (UTC))',
    ],
  ]) {
    const tier = parseTiersFromExpr(
      `${input} ? tier("a", p * 2) : tier("b", p * 1)`
    )[0]
    if (!tier?.timeCondition) {
      throw new Error('Expected a parsed time condition')
    }
    expect(timeTierConditionText(tier.timeCondition, (key) => key, 'en')).toBe(
      expected
    )
  }
})

it('keeps explicit zero rates visible and applies group and token-unit conversion to both bounds', () => {
  const zeroExpression =
    'hour("UTC") < 12 ? tier("peak", p * 2 + c * 8) : tier("off_peak", p * 0 + c * 0)'
  const summary = getDynamicPricingSummary(
    { ...model, billing_expr: zeroExpression },
    { tokenUnit: 'K', groupRatioMultiplier: 0.5 }
  )
  expect(summary?.primaryEntries.map((entry) => entry.formattedRange)).toEqual([
    '$0 – $0.001',
    '$0 – $0.004',
  ])
  const { container } = render(
    <DynamicPricingBreakdown
      showExpression={false}
      billingExpr={zeroExpression}
    />
  )
  expect(container).toHaveTextContent('$0.0000')
})

it('shows price ranges in both public cards and table cells', () => {
  const summary = getDynamicPricingSummary(model, { tokenUnit: 'M' })
  const { container } = render(
    <>
      <ModelCard model={model} onClick={vi.fn()} />
      <ModelPriceCell model={model} />
    </>
  )
  expect(
    screen.queryByText('Special billing expression')
  ).not.toBeInTheDocument()
  for (const entry of summary?.primaryEntries ?? []) {
    expect(container).toHaveTextContent(
      entry.formattedRange ?? 'missing price range'
    )
  }
  expect(container).not.toHaveTextContent('weekday(')
})

it('shows weekday/time windows and both group prices in public model details', () => {
  vi.spyOn(api, 'get').mockResolvedValue({ data: { data: { groups: [] } } })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const { container, unmount } = render(
    <QueryClientProvider client={client}>
      <ModelDetailsContent
        model={model}
        groupRatio={{ default: 0.5 }}
        usableGroup={{ default: { desc: '', ratio: 0.5 } }}
        endpointMap={{}}
        autoGroups={[]}
        priceRate={1}
        usdExchangeRate={7}
        tokenUnit='M'
      />
    </QueryClientProvider>
  )
  expect(
    screen.queryByText('Special billing expression')
  ).not.toBeInTheDocument()
  expect(container).toHaveTextContent('Monday')
  expect(container).toHaveTextContent('Friday')
  expect(container).toHaveTextContent('09:00–12:00')
  expect(container).toHaveTextContent('14:00–18:00')
  expect(container).toHaveTextContent('Asia/Shanghai')
  expect(container).toHaveTextContent('Other times')
  expect(container).toHaveTextContent('$0.147059')
  expect(container).toHaveTextContent('$0.073529')
  expect(container).not.toHaveTextContent('weekday(')
  unmount()
  client.clear()
})

it.each([
  ['zhCN', zh.translation, '忙时', '闲时'],
  ['zhTW', zhTW.translation, '忙時', '閒時'],
] as const)(
  'highlights the recorded off-peak tier in %s without raw code',
  async (language, translations, peakLabel, offPeakLabel) => {
    i18next.addResourceBundle(language, 'translation', translations)
    await i18next.changeLanguage(language)
    const { container } = render(
      <DynamicPricingBreakdown
        compact
        showExpression={false}
        billingExpr={expression}
        matchedTierLabel='off_peak'
      />
    )
    expect(container).toHaveTextContent(peakLabel)
    expect(container).toHaveTextContent(offPeakLabel)
    expect(container).toHaveTextContent('星期一')
    expect(container).toHaveTextContent('星期五')
    expect(container).not.toHaveTextContent('weekday(')
    const matched = screen.getAllByText(i18next.t('Matched'))
    for (const badge of matched) {
      expect(badge.closest('td') ?? badge.parentElement).toHaveTextContent(
        offPeakLabel
      )
    }
  }
)
