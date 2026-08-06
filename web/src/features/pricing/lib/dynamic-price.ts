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
import { formatBillingCurrencyFromUSD } from '@/lib/currency'

import { TOKEN_UNIT_DIVISORS } from '../constants'
import type { PricingModel, TokenUnit } from '../types'
import {
  BILLING_PRICING_VARS,
  parseTiersFromExpr,
  splitBillingExprAndRequestRules,
  tryParseRequestRuleExpr,
  type BillingVar,
  type ParsedTier,
} from './billing-expr'
import { getDisplayGroupRatio } from './model-helpers'
import {
  tryParsePerSecondVideoPricingConfig,
  tryParseSeedreamPricingConfig,
  type PerSecondVideoPricingConfig,
  type SeedreamPricingConfig,
} from './tier-expr'

type DynamicPriceOptions = {
  tokenUnit: TokenUnit
  showRechargePrice?: boolean
  priceRate?: number
  usdExchangeRate?: number
  groupRatioMultiplier?: number
}

export type DynamicPriceEntry = {
  key: string
  field: string
  label: string
  shortLabel: string
  value: number
  formatted: string
  unit: 'token' | 'image' | 'second'
  isPrimary: boolean
  variable?: BillingVar
}

export type DynamicPricingSummary = {
  tiers: ParsedTier[]
  tier: ParsedTier | null
  tierCount: number
  hasRequestRules: boolean
  isSpecialExpression: boolean
  pricingUnit: 'token' | 'image' | 'second'
  rawExpression: string
  entries: DynamicPriceEntry[]
  primaryEntries: DynamicPriceEntry[]
  secondaryEntries: DynamicPriceEntry[]
}

const PRIMARY_DYNAMIC_FIELDS = new Set(['inputPrice', 'outputPrice'])

export function isDynamicPricingModel(model: PricingModel): boolean {
  return model.billing_mode === 'tiered_expr' && Boolean(model.billing_expr)
}

export function getDynamicDisplayGroupRatio(
  model: PricingModel,
  selectedGroup?: string
): number {
  return getDisplayGroupRatio(model, selectedGroup)
}

function applyRechargeRate(
  price: number,
  showWithRecharge: boolean,
  priceRate: number,
  usdExchangeRate: number
): number {
  if (!showWithRecharge) return price
  return (price * priceRate) / usdExchangeRate
}

function formatDynamicFixedPrice(
  value: number,
  options: DynamicPriceOptions
): string {
  const groupRatio = options.groupRatioMultiplier ?? 1
  const priceRate = options.priceRate ?? 1
  const usdExchangeRate = options.usdExchangeRate ?? 1
  const displayPrice = applyRechargeRate(
    value * groupRatio,
    options.showRechargePrice ?? false,
    priceRate,
    usdExchangeRate
  )

  return formatBillingCurrencyFromUSD(displayPrice, {
    digitsLarge: 4,
    digitsSmall: 6,
    abbreviate: false,
  })
}

export function formatDynamicUnitPrice(
  valuePerMillionTokens: number,
  options: DynamicPriceOptions
): string {
  const groupRatio = options.groupRatioMultiplier ?? 1
  const priceRate = options.priceRate ?? 1
  const usdExchangeRate = options.usdExchangeRate ?? 1
  const priceUSD =
    (valuePerMillionTokens * groupRatio) /
    TOKEN_UNIT_DIVISORS[options.tokenUnit]
  const displayPrice = applyRechargeRate(
    priceUSD,
    options.showRechargePrice ?? false,
    priceRate,
    usdExchangeRate
  )

  return formatBillingCurrencyFromUSD(displayPrice, {
    digitsLarge: 4,
    digitsSmall: 6,
    abbreviate: false,
  })
}

export function getDynamicPricingTiers(model: PricingModel): ParsedTier[] {
  if (!isDynamicPricingModel(model)) return []
  const { billingExpr } = splitBillingExprAndRequestRules(
    model.billing_expr || ''
  )
  return parseTiersFromExpr(billingExpr)
}

export function hasDynamicRequestRules(model: PricingModel): boolean {
  if (!isDynamicPricingModel(model)) return false
  const { requestRuleExpr } = splitBillingExprAndRequestRules(
    model.billing_expr || ''
  )
  return Boolean(tryParseRequestRuleExpr(requestRuleExpr || '')?.length)
}

export function getDynamicPriceEntries(
  tier: ParsedTier | null,
  options: DynamicPriceOptions
): DynamicPriceEntry[] {
  if (!tier) return []

  return BILLING_PRICING_VARS.flatMap((variable) => {
    if (!variable.field) return []
    const value = Number(tier[variable.field])
    if (!Number.isFinite(value) || value <= 0) return []

    return [
      {
        key: variable.key,
        field: variable.field,
        label: variable.label,
        shortLabel: variable.shortLabel,
        value,
        formatted: formatDynamicUnitPrice(value, options),
        unit: 'token' as const,
        isPrimary: PRIMARY_DYNAMIC_FIELDS.has(variable.field),
        variable,
      },
    ]
  }).sort((a, b) => {
    const aPrimary = PRIMARY_DYNAMIC_FIELDS.has(a.field)
    const bPrimary = PRIMARY_DYNAMIC_FIELDS.has(b.field)
    if (aPrimary !== bPrimary) return aPrimary ? -1 : 1
    return 0
  })
}

function buildSeedreamPriceEntries(
  config: SeedreamPricingConfig,
  options: DynamicPriceOptions
): DynamicPriceEntry[] {
  const entries =
    config.variant === 'pro'
      ? [
          {
            key: 'seedream-output-standard',
            field: 'outputImagePrice',
            label: 'Output image up to 2.61 MP',
            shortLabel: 'Output image up to 2.61 MP',
            value: config.outputImagePrice,
            isPrimary: true,
          },
          {
            key: 'seedream-output-large',
            field: 'largeOutputImagePrice',
            label: 'Output image above 2.61 MP',
            shortLabel: 'Output image above 2.61 MP',
            value: config.largeOutputImagePrice,
            isPrimary: true,
          },
          {
            key: 'seedream-input',
            field: 'inputImagePrice',
            label: 'Input image after the first free image',
            shortLabel: 'Input image after the first free image',
            value: config.inputImagePrice,
            isPrimary: false,
          },
        ]
      : [
          {
            key: 'seedream-output',
            field: 'outputImagePrice',
            label: 'Output image',
            shortLabel: 'Output image',
            value: config.outputImagePrice,
            isPrimary: true,
          },
        ]

  return entries.map((entry) => ({
    ...entry,
    formatted: formatDynamicFixedPrice(entry.value, options),
    unit: 'image' as const,
  }))
}

export function getSeedreamDynamicPriceEntries(
  expression: string | null | undefined,
  options: DynamicPriceOptions
): DynamicPriceEntry[] {
  const config = tryParseSeedreamPricingConfig(expression)
  return config ? buildSeedreamPriceEntries(config, options) : []
}

function buildPerSecondVideoPriceEntries(
  config: PerSecondVideoPricingConfig,
  options: DynamicPriceOptions
): DynamicPriceEntry[] {
  return config.rows.map((row) => ({
    key: `video-second-${row.resolution}`,
    field: `pricePerSecond:${row.resolution}`,
    label: row.resolution,
    shortLabel: row.resolution,
    value: row.pricePerSecond,
    formatted: formatDynamicFixedPrice(row.pricePerSecond, options),
    unit: 'second' as const,
    isPrimary: true,
  }))
}

export function getPerSecondVideoDynamicPriceEntries(
  expression: string | null | undefined,
  options: DynamicPriceOptions
): DynamicPriceEntry[] {
  const config = tryParsePerSecondVideoPricingConfig(expression)
  return config ? buildPerSecondVideoPriceEntries(config, options) : []
}

export function getDynamicPricingSummary(
  model: PricingModel,
  options: DynamicPriceOptions
): DynamicPricingSummary | null {
  if (!isDynamicPricingModel(model)) return null

  const tiers = getDynamicPricingTiers(model)
  const tier = tiers[0] || null
  const rawExpression = model.billing_expr || ''
  const perSecondVideoEntries = getPerSecondVideoDynamicPriceEntries(
    rawExpression,
    options
  )
  const seedreamEntries = getSeedreamDynamicPriceEntries(rawExpression, options)
  let entries = getDynamicPriceEntries(tier, options)
  let pricingUnit: DynamicPricingSummary['pricingUnit'] = 'token'
  if (perSecondVideoEntries.length > 0) {
    entries = perSecondVideoEntries
    pricingUnit = 'second'
  } else if (seedreamEntries.length > 0) {
    entries = seedreamEntries
    pricingUnit = 'image'
  }

  return {
    tiers,
    tier,
    tierCount:
      perSecondVideoEntries.length || seedreamEntries.length > 0
        ? entries.length
        : tiers.length,
    hasRequestRules: hasDynamicRequestRules(model),
    isSpecialExpression:
      rawExpression.trim().length > 0 &&
      tiers.length === 0 &&
      perSecondVideoEntries.length === 0 &&
      seedreamEntries.length === 0,
    pricingUnit,
    rawExpression,
    entries,
    primaryEntries: entries.filter((entry) => entry.isPrimary),
    secondaryEntries: entries.filter((entry) => !entry.isPrimary),
  }
}
