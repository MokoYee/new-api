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
import type {
  BillingUsageSchema,
  BillingUsageUnit,
  PricingModel,
  TokenUnit,
} from '../types'
import {
  BILLING_PRICING_VARS,
  getCurrentTimePricingTiers,
  parseTiersFromExpr,
  splitBillingExprAndRequestRules,
  tryParseRequestRuleExpr,
  type BillingVar,
  type ParsedTaskTier,
  type ParsedTier,
} from './billing-expr'
import { compileBillingExpression } from './billing-expression/parser'
import { getDisplayGroupRatio } from './model-helpers'
import { withPluginPricing } from './plugin-pricing'
import {
  evaluateTaskVisualConfig,
  getTaskNumberFields,
  tryParseTaskVisualConfig,
} from './task-expr'
import { getTaskPricingDisplayTiers } from './task-matrix-display'
import {
  tryParseVideoPricingConfig,
  tryParsePerSecondVideoPricingConfig,
  tryParseSeedreamPricingConfig,
  type VideoPricingConfig,
  type PerSecondVideoPricingConfig,
  type SeedreamPricingConfig,
} from './tier-expr'

export type DynamicPriceOptions = {
  tokenUnit: TokenUnit
  showCurrencySymbol?: boolean
  showRechargePrice?: boolean
  priceRate?: number
  usdExchangeRate?: number
  groupRatioMultiplier?: number
  usageSchema?: BillingUsageSchema
  now?: Date
}

export type DynamicPriceLabelKind = 'i18n' | 'schema'

export type DynamicPriceEntry = {
  freeUnits?: number
  isPrimary?: boolean
  key: string
  field: string
  label: string
  shortLabel: string
  /** `schema` labels are raw usage-field names and must not go through `t()`. */
  labelKind: DynamicPriceLabelKind
  value: number
  formatted: string
  formattedRange?: string
  minValue?: number
  maxValue?: number
  unit: 'token' | BillingUsageUnit | 'request' | 'image'
  unitLabel?: string | Record<string, string>
  variable?: BillingVar
  description?: string | Record<string, string>
}

export type CardExamplePrice = {
  label: string
  total: number
  formatted: string
}

export type DynamicPricingTier = ParsedTier | ParsedTaskTier

export type DynamicPricingSummary = {
  pricingUnit?: 'token' | 'image' | 'second'
  videoPricing?: VideoPricingConfig
  tiers: DynamicPricingTier[]
  tier: DynamicPricingTier | null
  tierCount: number
  hasRequestRules: boolean
  isSpecialExpression: boolean
  rawExpression: string
  entries: DynamicPriceEntry[]
  primaryEntries: DynamicPriceEntry[]
  secondaryEntries: DynamicPriceEntry[]
  isTaskUsage: boolean
  isTimePricing?: boolean
  isMixedBilling?: boolean
  providerCount?: number
  hasUnconfiguredProviders?: boolean
}

export function getTaskUsageQuantityUnitLabelKey(
  unit: BillingUsageUnit | undefined
): string {
  if (unit === 'second') return 's'
  if (unit === 'token') return 'token (unit)'
  if (unit === 'credit') return 'credit'
  return 'unit'
}

export function getTaskUsagePriceUnitLabelKey(
  unit: BillingUsageUnit | undefined
): string {
  if (unit === 'second') return 'second'
  if (unit === 'token') return '1M token'
  if (unit === 'credit') return 'credit'
  return 'unit'
}

export function getDynamicPriceUnitLabelKey(
  entry: DynamicPriceEntry
): string | null {
  if (entry.unit === 'second') return 's'
  if (entry.unit === 'count') return 'unit'
  if (entry.unit === 'credit') return 'credit'
  // Chat token entries also use unit 'token' but keep the 1M-token label.
  if (entry.unit === 'token' && !entry.variable) return '1M token'
  if (entry.unit === 'request') return 'request'
  if (entry.unit === 'image') return 'image'
  return null
}

const PRIMARY_DYNAMIC_FIELDS = new Set(['inputPrice', 'outputPrice'])

function isTaskPricingTier(tier: DynamicPricingTier): tier is ParsedTaskTier {
  return (
    Object.hasOwn(tier, 'unitPrices') &&
    typeof (tier as ParsedTaskTier).unitPrices === 'object'
  )
}

export function isDynamicPricingModel(model: PricingModel): boolean {
  if (model.billing_plugin_variants?.length) {
    return model.billing_plugin_variants.some(
      (variant) =>
        variant.billing_mode !== 'ratio' && Boolean(variant.billing_expr)
    )
  }
  return model.billing_mode === 'tiered_expr' && Boolean(model.billing_expr)
}

export function hasTaskUsageSchema(model: PricingModel): boolean {
  return Object.keys(model.billing_usage_schema ?? {}).length > 0
}

export function isTaskUsagePricingModel(model: PricingModel): boolean {
  if (
    tryParseVideoPricingConfig(model.billing_expr) ||
    tryParsePerSecondVideoPricingConfig(model.billing_expr) ||
    tryParseSeedreamPricingConfig(model.billing_expr)
  ) {
    return false
  }
  return model.billing_mode === 'tiered_expr' && hasTaskUsageSchema(model)
}

export function isUnconfiguredTaskUsageModel(model: PricingModel): boolean {
  if (model.billing_plugin_variants?.length) {
    return model.billing_plugin_variants.every((variant) =>
      variant.billing_mode === 'ratio'
        ? isUnconfiguredTaskUsageModel(withPluginPricing(model, variant))
        : !variant.billing_expr
    )
  }
  return (
    model.quota_type !== 1 &&
    hasTaskUsageSchema(model) &&
    !isDynamicPricingModel(model)
  )
}

export function getTaskPricingUnit(
  model: PricingModel
): BillingUsageUnit | null {
  const primaryField = getTaskNumberFields(model.billing_usage_schema)[0]
  return primaryField?.[1].unit ?? null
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
    showSymbol: options.showCurrencySymbol ?? true,
    digitsLarge: 4,
    digitsSmall: 6,
    abbreviate: false,
  })
}

export function formatTaskUsageUnitPrice(
  valuePerUnit: number,
  options: DynamicPriceOptions
): string {
  const groupRatio = options.groupRatioMultiplier ?? 1
  const priceRate = options.priceRate ?? 1
  const usdExchangeRate = options.usdExchangeRate ?? 1
  const priceUSD = valuePerUnit * groupRatio
  const displayPrice = applyRechargeRate(
    priceUSD,
    options.showRechargePrice ?? false,
    priceRate,
    usdExchangeRate
  )

  return formatBillingCurrencyFromUSD(displayPrice, {
    showSymbol: options.showCurrencySymbol ?? true,
    digitsLarge: 4,
    digitsSmall: 6,
    abbreviate: false,
  })
}

export function getDynamicPricingTiers(
  model: PricingModel
): DynamicPricingTier[] {
  if (model.billing_plugin_variants?.length) {
    return model.billing_plugin_variants.flatMap((variant) =>
      getDynamicPricingTiers(withPluginPricing(model, variant))
    )
  }
  if (!isDynamicPricingModel(model)) return []
  const { billingExpr } = splitBillingExprAndRequestRules(
    model.billing_expr || ''
  )
  if (isTaskUsagePricingModel(model)) {
    return getTaskPricingDisplayTiers(billingExpr, model.billing_usage_schema)
  }
  return parseTiersFromExpr(billingExpr)
}

export function hasDynamicRequestRules(model: PricingModel): boolean {
  if (model.billing_plugin_variants?.length) {
    return model.billing_plugin_variants.some((variant) =>
      hasDynamicRequestRules(withPluginPricing(model, variant))
    )
  }
  if (!isDynamicPricingModel(model)) return false
  const { requestRuleExpr } = splitBillingExprAndRequestRules(
    model.billing_expr || ''
  )
  if (tryParseRequestRuleExpr(requestRuleExpr || '')?.length) return true
  const compiled = compileBillingExpression(model.billing_expr || '')
  return compiled.status === 'ready' && compiled.requestRules.length > 0
}

export function getDynamicPriceEntries(
  tier: DynamicPricingTier | null,
  options: DynamicPriceOptions
): DynamicPriceEntry[] {
  if (!tier) return []
  if (
    !isTaskPricingTier(tier) &&
    tier.billingUnit === 'request' &&
    typeof tier.fixedPrice === 'number'
  ) {
    return [
      {
        key: 'fixed',
        field: 'fixedPrice',
        label: tier.imageCount ? 'Price per image' : 'Price per request',
        shortLabel: tier.imageCount ? 'Per image' : 'Per-call',
        labelKind: 'i18n',
        value: tier.fixedPrice,
        formatted: formatTaskUsageUnitPrice(tier.fixedPrice, options),
        unit: tier.imageCount ? 'image' : 'request',
      },
    ]
  }

  if (isTaskPricingTier(tier) && options.usageSchema) {
    const usageEntries: DynamicPriceEntry[] = getTaskNumberFields(
      options.usageSchema
    ).flatMap(([field, definition]) => {
      const value = Number(tier.unitPrices[field])
      if (!Number.isFinite(value) || value < 0 || !definition.unit) return []
      return [
        {
          key: field,
          field,
          label: field,
          shortLabel: field,
          labelKind: 'schema',
          value,
          formatted: formatTaskUsageUnitPrice(value, options),
          unit: definition.unit,
          unitLabel: definition.unitLabel,
          description: definition.description,
          ...(tier.freeUnits?.[field]
            ? { freeUnits: tier.freeUnits[field] }
            : {}),
        } satisfies DynamicPriceEntry,
      ]
    })
    if (tier.constant > 0) {
      usageEntries.push({
        key: 'constant',
        field: 'constant',
        label: 'Additional charge',
        shortLabel: 'Additional charge',
        labelKind: 'i18n',
        value: tier.constant,
        formatted: formatTaskUsageUnitPrice(tier.constant, options),
        unit: 'request',
      })
    }
    return usageEntries
  }

  return BILLING_PRICING_VARS.flatMap((variable) => {
    if (!variable.field) return []
    const value = Number((tier as ParsedTier)[variable.field])
    if (!Number.isFinite(value) || value < 0) return []
    // Same-price reads can stay in the expression to preserve accounting for
    // overlapping usage. They do not need a separate displayed price. Keep
    // explicit zero prices visible, even when the input itself is free.
    if (
      variable.key === 'cr' &&
      value !== 0 &&
      value === (tier as ParsedTier).inputPrice
    ) {
      return []
    }

    let label = variable.label
    let shortLabel = variable.shortLabel
    if (variable.key === 'cc') {
      if (typeof (tier as ParsedTier).cacheCreate1hPrice === 'number') {
        label = 'Cache Creation (5m)'
        shortLabel = 'Cache Write (5m)'
      } else if (typeof (tier as ParsedTier).cacheCreate12hPrice === 'number') {
        label = 'Cache Creation (30m)'
        shortLabel = 'Cache Write (30m)'
      }
    }
    return [
      {
        key: variable.key,
        field: variable.field,
        label,
        shortLabel,
        labelKind: 'i18n' as const,
        value,
        formatted: formatDynamicUnitPrice(value, options),
        unit: 'token' as const,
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
  let entries: Array<
    Pick<
      DynamicPriceEntry,
      'key' | 'field' | 'label' | 'shortLabel' | 'value' | 'isPrimary'
    >
  >
  if (config.variant === 'pro') {
    const splitInputPrice =
      config.layerDecomposition &&
      config.layerDecomposition.inputImagePrice !== config.inputImagePrice
    entries = [
      {
        key: 'seedream-output-standard',
        field: 'outputImagePrice',
        label: config.layerDecomposition
          ? 'Image generation output up to 2.61 MP'
          : 'Output image up to 2.61 MP',
        shortLabel: config.layerDecomposition
          ? 'Image generation output up to 2.61 MP'
          : 'Output image up to 2.61 MP',
        value: config.outputImagePrice,
        isPrimary: true,
      },
      {
        key: 'seedream-output-large',
        field: 'largeOutputImagePrice',
        label: config.layerDecomposition
          ? 'Image generation output above 2.61 MP'
          : 'Output image above 2.61 MP',
        shortLabel: config.layerDecomposition
          ? 'Image generation output above 2.61 MP'
          : 'Output image above 2.61 MP',
        value: config.largeOutputImagePrice,
        isPrimary: true,
      },
      ...(config.layerDecomposition
        ? [
            {
              key: 'seedream-layer-output-standard',
              field: 'layerOutputImagePrice',
              label: 'Layer decomposition output up to 2.61 MP',
              shortLabel: 'Layer decomposition output up to 2.61 MP',
              value: config.layerDecomposition.outputImagePrice,
              isPrimary: true,
            },
            {
              key: 'seedream-layer-output-large',
              field: 'layerLargeOutputImagePrice',
              label: 'Layer decomposition output above 2.61 MP',
              shortLabel: 'Layer decomposition output above 2.61 MP',
              value: config.layerDecomposition.largeOutputImagePrice,
              isPrimary: true,
            },
          ]
        : []),
      {
        key: 'seedream-input',
        field: 'inputImagePrice',
        label: splitInputPrice
          ? 'Image generation input after the first free image'
          : 'Input image after the first free image',
        shortLabel: splitInputPrice
          ? 'Image generation input after the first free image'
          : 'Input image after the first free image',
        value: config.inputImagePrice,
        isPrimary: false,
      },
      ...(config.layerDecomposition &&
      config.layerDecomposition.inputImagePrice !== config.inputImagePrice
        ? [
            {
              key: 'seedream-layer-input',
              field: 'layerInputImagePrice',
              label: 'Layer decomposition input after the first free image',
              shortLabel:
                'Layer decomposition input after the first free image',
              value: config.layerDecomposition.inputImagePrice,
              isPrimary: false,
            },
          ]
        : []),
    ]
  } else {
    entries = [
      {
        key: 'seedream-output',
        field: 'outputImagePrice',
        label: 'Output image',
        shortLabel: 'Output image',
        value: config.outputImagePrice,
        isPrimary: true,
      },
    ]
  }

  return entries.map((entry) => ({
    ...entry,
    labelKind: 'i18n' as const,
    formatted: formatTaskUsageUnitPrice(entry.value, options),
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
    labelKind: 'i18n' as const,
    shortLabel: row.resolution,
    value: row.pricePerSecond,
    formatted: formatTaskUsageUnitPrice(row.pricePerSecond, options),
    unit: 'second' as const,
    isPrimary: true,
  }))
}

function buildVideoPriceEntries(
  config: VideoPricingConfig,
  options: DynamicPriceOptions
): DynamicPriceEntry[] {
  const outputVariable = BILLING_PRICING_VARS.find(
    (variable) => variable.key === 'c'
  )
  return config.rows.flatMap((row) => {
    const resolution = row.resolution || 'Other'
    return [
      {
        key: `video-${resolution}-with-video`,
        field: `video:${resolution}:with-video`,
        label: `${resolution} · ${row.withVideoTier}`,
        shortLabel: `${resolution} · ${row.withVideoTier}`,
        labelKind: 'schema' as const,
        value: row.withVideoUnitCost,
        formatted: formatDynamicUnitPrice(row.withVideoUnitCost, options),
        unit: 'token' as const,
        isPrimary: true,
        variable: outputVariable,
      },
      {
        key: `video-${resolution}-without-video`,
        field: `video:${resolution}:without-video`,
        label: `${resolution} · ${row.withoutVideoTier}`,
        shortLabel: `${resolution} · ${row.withoutVideoTier}`,
        labelKind: 'schema' as const,
        value: row.withoutVideoUnitCost,
        formatted: formatDynamicUnitPrice(row.withoutVideoUnitCost, options),
        unit: 'token' as const,
        isPrimary: true,
        variable: outputVariable,
      },
    ]
  })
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
  const variants = model.billing_plugin_variants
  if (variants?.length) {
    const summaries = variants.flatMap((variant) => {
      const summary = getDynamicPricingSummary(
        withPluginPricing(model, variant),
        options
      )
      return summary ? [summary] : []
    })
    const perCallEntries: DynamicPriceEntry[] = []
    if (
      model.quota_type === 1 &&
      typeof model.model_price === 'number' &&
      variants.some((variant) => variant.billing_mode === 'ratio')
    ) {
      perCallEntries.push({
        key: 'modelPrice',
        field: 'modelPrice',
        label: 'Price per request',
        shortLabel: 'Per-call',
        labelKind: 'i18n',
        value: model.model_price,
        formatted: formatTaskUsageUnitPrice(model.model_price, options),
        unit: 'request',
      })
    }
    const ranges = new Map<
      string,
      { entry: DynamicPriceEntry; min: number; max: number }
    >()
    for (const providerEntries of [
      ...summaries.map((summary) => summary.entries),
      perCallEntries,
    ]) {
      for (const entry of providerEntries) {
        // Identical field names with different units describe different prices.
        const key = `${entry.field}:${entry.unit}`
        const range = ranges.get(key)
        const merged = range?.entry ?? { ...entry, key }
        if (range && merged.freeUnits !== entry.freeUnits) {
          delete merged.freeUnits
        }
        if (
          !merged.unitLabel ||
          (typeof merged.unitLabel === 'object' &&
            Object.keys(merged.unitLabel).length === 0)
        ) {
          merged.unitLabel = entry.unitLabel
        }
        ranges.set(key, {
          entry: merged,
          min: Math.min(range?.min ?? Infinity, entry.minValue ?? entry.value),
          max: Math.max(range?.max ?? -Infinity, entry.maxValue ?? entry.value),
        })
      }
    }
    const entries = [...ranges.values()].map(({ entry, min, max }) => ({
      ...entry,
      value: min,
      minValue: min,
      maxValue: max,
      formatted: formatTaskUsageUnitPrice(min, options),
      formattedRange:
        min === max
          ? undefined
          : `${formatTaskUsageUnitPrice(min, options)} – ${formatTaskUsageUnitPrice(max, options)}`,
    }))
    const primaryKeys = new Set(
      summaries.flatMap((summary) =>
        summary.primaryEntries
          .slice(0, 1)
          .map((entry) => `${entry.field}:${entry.unit}`)
      )
    )
    const primary = entries.filter(
      (entry) =>
        (entry.unit !== 'request' && entry.unit !== 'image') ||
        entry.field === 'modelPrice'
    )
    primary.sort(
      (a, b) => Number(primaryKeys.has(b.key)) - Number(primaryKeys.has(a.key))
    )
    const tiers = summaries.flatMap((summary) => summary.tiers)
    return {
      tiers,
      tier: summaries[0]?.tier ?? null,
      tierCount: tiers.length,
      hasRequestRules: summaries.some((summary) => summary.hasRequestRules),
      isSpecialExpression:
        perCallEntries.length === 0 &&
        summaries.length > 0 &&
        summaries.every((summary) => summary.isSpecialExpression),
      rawExpression: summaries[0]?.rawExpression ?? '',
      entries,
      primaryEntries: primary,
      secondaryEntries: entries.filter(
        (entry) =>
          (entry.unit === 'request' || entry.unit === 'image') &&
          entry.field !== 'modelPrice'
      ),
      isTaskUsage: true,
      providerCount: variants.length >= 2 ? variants.length : undefined,
      hasUnconfiguredProviders: variants.some((variant) =>
        variant.billing_mode === 'ratio'
          ? isUnconfiguredTaskUsageModel(withPluginPricing(model, variant))
          : !variant.billing_expr
      ),
    }
  }
  if (!isDynamicPricingModel(model)) return null

  const rawExpression = model.billing_expr || ''
  {
    const tiers: DynamicPricingTier[] = []
    const tier = null
    const isTaskUsage = isTaskUsagePricingModel(model)
    let entries: DynamicPriceEntry[] = []
    // 旧 Go 视频和图片表达式保留原展示，插件模型按其用量契约解析。
    const videoEntries = isTaskUsage
      ? []
      : getPerSecondVideoDynamicPriceEntries(rawExpression, options)
    const imageEntries = isTaskUsage
      ? []
      : getSeedreamDynamicPriceEntries(rawExpression, options)
    const fixedEntries = videoEntries.length ? videoEntries : imageEntries
    if (fixedEntries.length > 0) {
      return {
        tiers,
        tier,
        tierCount: fixedEntries.length,
        hasRequestRules: hasDynamicRequestRules(model),
        isSpecialExpression: false,
        pricingUnit: videoEntries.length ? 'second' : 'image',
        rawExpression,
        entries: fixedEntries,
        primaryEntries: fixedEntries.filter((entry) => entry.isPrimary),
        secondaryEntries: fixedEntries.filter((entry) => !entry.isPrimary),
        isTaskUsage: false,
      }
    }

    const videoConfig = tryParseVideoPricingConfig(rawExpression)
    if (videoConfig) {
      entries = buildVideoPriceEntries(videoConfig, options)
      return {
        tiers,
        tier,
        tierCount: videoConfig.rows.length,
        hasRequestRules: hasDynamicRequestRules(model),
        isSpecialExpression: false,
        pricingUnit: 'token',
        rawExpression,
        entries,
        primaryEntries: entries,
        secondaryEntries: [],
        isTaskUsage: false,
        videoPricing: videoConfig,
      }
    }
  }

  const tiers = getDynamicPricingTiers(model)
  const isTaskUsage = isTaskUsagePricingModel(model)
  const baseExpression = splitBillingExprAndRequestRules(
    model.billing_expr || ''
  ).billingExpr
  const timePricing =
    !isTaskUsage &&
    (tiers.some((tier) => 'timeCondition' in tier) ||
      getCurrentTimePricingTiers(baseExpression, options.now ?? new Date()) !==
        null)
  const summaryTiers = tiers
  const tier = isTaskUsage
    ? (summaryTiers.at(-1) ?? null)
    : (summaryTiers[0] ?? null)
  let entries = getDynamicPriceEntries(tier, {
    ...options,
    usageSchema: model.billing_usage_schema,
  })
  let isMixedBilling = false
  if (!isTaskUsage) {
    const tokenTier = summaryTiers.find(
      (item) => !isTaskPricingTier(item) && item.billingUnit !== 'request'
    )
    const requestTier = summaryTiers.find(
      (item) => !isTaskPricingTier(item) && item.billingUnit === 'request'
    )
    if (tokenTier && requestTier) {
      isMixedBilling = true
      entries = [
        ...getDynamicPriceEntries(tokenTier, options),
        ...getDynamicPriceEntries(requestTier, options),
      ]
    }
  }
  if (isTaskUsage) {
    const priceRanges = new Map<string, { min: number; max: number }>()
    for (const [field] of getTaskNumberFields(model.billing_usage_schema)) {
      let min = Number.POSITIVE_INFINITY
      let max = Number.NEGATIVE_INFINITY
      for (const taskTier of tiers) {
        if (!isTaskPricingTier(taskTier)) continue
        const value = Number(taskTier.unitPrices[field])
        if (!Number.isFinite(value) || value < 0) continue
        min = Math.min(min, value)
        max = Math.max(max, value)
      }
      if (Number.isFinite(min) && Number.isFinite(max)) {
        priceRanges.set(field, { min, max })
      }
    }
    entries = entries.map((entry) => {
      // 卡片只展示各档位共同的免费用量，差异留在详细规则中逐项列明。
      if (
        tiers.some(
          (tier) =>
            isTaskPricingTier(tier) &&
            tier.freeUnits?.[entry.field] !== entry.freeUnits
        )
      ) {
        entry = { ...entry }
        delete entry.freeUnits
      }
      const range = priceRanges.get(entry.field)
      if (!range) return entry
      return {
        ...entry,
        minValue: range.min,
        maxValue: range.max,
        formattedRange:
          range.min === range.max
            ? undefined
            : `${formatTaskUsageUnitPrice(range.min, options)} – ${formatTaskUsageUnitPrice(range.max, options)}`,
      }
    })
  }
  if (timePricing) {
    entries = entries.map((entry) => {
      const prices = tiers.map((candidate) =>
        Number((candidate as ParsedTier)[entry.field])
      )
      const min = Math.min(...prices)
      const max = Math.max(...prices)
      if (!Number.isFinite(min) || !Number.isFinite(max) || min === max) {
        return entry
      }
      return {
        ...entry,
        formattedRange: `${formatDynamicUnitPrice(min, options)} – ${formatDynamicUnitPrice(max, options)}`,
      }
    })
  }
  return {
    tiers,
    tier,
    pricingUnit: 'token',
    tierCount: tiers.length,
    hasRequestRules: hasDynamicRequestRules(model),
    isSpecialExpression: rawExpression.trim().length > 0 && tiers.length === 0,
    rawExpression,
    entries,
    primaryEntries: isTaskUsage
      ? entries.filter(
          (entry) => entry.unit !== 'request' && entry.unit !== 'image'
        )
      : entries.filter(
          (entry) =>
            entry.unit === 'request' ||
            entry.unit === 'image' ||
            PRIMARY_DYNAMIC_FIELDS.has(entry.field)
        ),
    secondaryEntries: isTaskUsage
      ? entries.filter(
          (entry) => entry.unit === 'request' || entry.unit === 'image'
        )
      : entries.filter(
          (entry) =>
            entry.unit !== 'request' &&
            entry.unit !== 'image' &&
            !PRIMARY_DYNAMIC_FIELDS.has(entry.field)
        ),
    isTaskUsage,
    isTimePricing: timePricing,
    ...(isMixedBilling ? { isMixedBilling } : {}),
  }
}

export function getCardExamplePrice(
  model: PricingModel,
  options: DynamicPriceOptions
): CardExamplePrice | null {
  if (model.billing_plugin_variants?.length) {
    const variant = model.billing_plugin_variants.find(
      (provider) => provider.billing_expr
    )
    return variant
      ? getCardExamplePrice(withPluginPricing(model, variant), options)
      : null
  }
  if (!isTaskUsagePricingModel(model)) return null
  const schema = model.billing_usage_schema
  const firstExample = model.billing_usage_examples?.[0]
  if (!schema || !firstExample) return null

  const { billingExpr } = splitBillingExprAndRequestRules(
    model.billing_expr || ''
  )
  const config = tryParseTaskVisualConfig(billingExpr, schema)
  if (!config) return null

  const result = evaluateTaskVisualConfig(config, firstExample.facts, schema)
  if (!result) return null

  return {
    label: firstExample.label,
    total: result.total,
    formatted: formatTaskUsageUnitPrice(result.total, options),
  }
}
