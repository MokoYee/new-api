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
  BILLING_CACHE_VAR_MAP,
  CLAUDE_CACHE_CREATION_1H_MULTIPLIER,
  OPENAI_CACHE_CREATION_12H_MULTIPLIER,
  splitBillingExprAndRequestRules,
} from './billing-expr'
import { compileBillingExpression } from './billing-expression/parser'
import { evaluateBillingExpression } from './billing-expression/runtime'
import type {
  BillingSimulationContext,
  ExpressionNode,
  TokenVariable,
} from './billing-expression/types'

export const CACHE_MODE_TIMED = 'timed'
export const CACHE_MODE_GENERIC = 'generic'
export type VideoPricingRow = {
  resolution: string | null
  withVideoTier: string
  withoutVideoTier: string
  withVideoUnitCost: number
  withoutVideoUnitCost: number
}

export type VideoPricingConfig = {
  rows: VideoPricingRow[]
}

export type PerSecondVideoPricingRow = {
  resolution: string
  tier: string
  pricePerSecond: number
}

export type PerSecondVideoPricingConfig = {
  rows: PerSecondVideoPricingRow[]
}

export type SeedreamPricingConfig =
  | {
      variant: 'pro'
      inputImagePrice: number
      outputImagePrice: number
      largeOutputImagePrice: number
      layerDecomposition?: {
        inputImagePrice: number
        outputImagePrice: number
        largeOutputImagePrice: number
      }
    }
  | {
      variant: 'lite'
      outputImagePrice: number
    }

export type CacheMode = typeof CACHE_MODE_TIMED | typeof CACHE_MODE_GENERIC

export type TierConditionInput = {
  var: 'p' | 'c' | 'len'
  op: '<' | '<=' | '>' | '>='
  value: number | string
}

export type VisualTier = {
  billing_unit?: 'token' | 'request'
  fixed_price?: string
  label: string
  conditions: TierConditionInput[]
  input_unit_cost: number
  output_unit_cost: number
  cache_mode: CacheMode
  cache_read_unit_cost?: number
  cache_create_unit_cost?: number
  cache_create_1h_unit_cost?: number
  cache_create_12h_unit_cost?: number
  image_unit_cost?: number
  image_output_unit_cost?: number
  audio_input_unit_cost?: number
  audio_output_unit_cost?: number
  [field: string]: unknown
}

export type VisualConfig = {
  tiers: VisualTier[]
}

function getTierCacheMode(
  tier: Partial<VisualTier> | null | undefined
): CacheMode {
  if (tier?.cache_mode === CACHE_MODE_TIMED) return CACHE_MODE_TIMED
  if (tier?.cache_mode === CACHE_MODE_GENERIC) return CACHE_MODE_GENERIC
  return Number(tier?.cache_create_1h_unit_cost) > 0
    ? CACHE_MODE_TIMED
    : CACHE_MODE_GENERIC
}

function normalizeVisualTier(tier: Partial<VisualTier> = {}): VisualTier {
  return {
    label: tier.label ?? '',
    input_unit_cost: Number(tier.input_unit_cost) || 0,
    output_unit_cost: Number(tier.output_unit_cost) || 0,
    cache_mode: getTierCacheMode(tier),
    conditions: Array.isArray(tier.conditions) ? tier.conditions : [],
    ...tier,
    cache_read_unit_cost: Number(tier.cache_read_unit_cost) || 0,
    cache_create_unit_cost: Number(tier.cache_create_unit_cost) || 0,
    cache_create_1h_unit_cost: Number(tier.cache_create_1h_unit_cost) || 0,
    cache_create_12h_unit_cost: Number(tier.cache_create_12h_unit_cost) || 0,
    image_unit_cost: Number(tier.image_unit_cost) || 0,
    image_output_unit_cost: Number(tier.image_output_unit_cost) || 0,
    audio_input_unit_cost: Number(tier.audio_input_unit_cost) || 0,
    audio_output_unit_cost: Number(tier.audio_output_unit_cost) || 0,
  }
}

export function createDefaultVisualConfig(): VisualConfig {
  return {
    tiers: [
      normalizeVisualTier({
        conditions: [],
        input_unit_cost: 0,
        output_unit_cost: 0,
        label: 'base',
        cache_mode: CACHE_MODE_GENERIC,
      }),
    ],
  }
}

function normalizeVisualConfig(
  config: VisualConfig | null | undefined
): VisualConfig {
  if (!config || !Array.isArray(config.tiers) || config.tiers.length === 0) {
    return createDefaultVisualConfig()
  }
  return {
    ...config,
    tiers: config.tiers.map((tier) => normalizeVisualTier(tier)),
  }
}

function buildConditionStr(conditions: TierConditionInput[]): string {
  if (!conditions || conditions.length === 0) return ''
  return conditions
    .filter((c) => c.var && c.op && c.value != null && c.value !== '')
    .map((c) => `${c.var} ${c.op} ${c.value}`)
    .join(' && ')
}

function buildTierBodyExpr(tier: VisualTier): string {
  if (tier.billing_unit === 'request') return `fixed(${tier.fixed_price ?? ''})`
  const parts: string[] = []
  const ic = Number(tier.input_unit_cost) || 0
  const oc = Number(tier.output_unit_cost) || 0
  parts.push(`p * ${ic}`)
  parts.push(`c * ${oc}`)
  for (const cv of BILLING_CACHE_VAR_MAP) {
    const v = Number((tier as Record<string, unknown>)[cv.field]) || 0
    if (v !== 0) parts.push(`${cv.exprVar} * ${v}`)
  }
  return parts.join(' + ')
}

export function generateExprFromVisualConfig(
  config: VisualConfig | null | undefined
): string {
  if (!config || !config.tiers || config.tiers.length === 0) {
    return 'p * 0 + c * 0'
  }
  const tiers = config.tiers

  if (tiers.length === 1) {
    const tier = tiers[0]
    const label = tier.label || 'default'
    const body = `tier("${label}", ${buildTierBodyExpr(tier)})`
    const cond = buildConditionStr(tier.conditions)
    if (cond) {
      return `${cond} ? ${body} : p * 0 + c * 0`
    }
    return body
  }

  const parts: string[] = []
  for (let i = 0; i < tiers.length; i++) {
    const tier = tiers[i]
    const label = tier.label || `tier_${i + 1}`
    const body = `tier("${label}", ${buildTierBodyExpr(tier)})`
    const cond = buildConditionStr(tier.conditions)

    if (cond) {
      parts.push(`${cond} ? ${body}`)
    } else {
      parts.push(body)
    }
  }
  if (buildConditionStr(tiers.at(-1)?.conditions ?? [])) {
    parts.push('p * 0 + c * 0')
  }
  return parts.join(' : ')
}

export function tryParseVisualConfig(
  exprStr: string | null | undefined
): VisualConfig | null {
  if (!exprStr) return null
  try {
    let body = exprStr
    const versionMatch = body.match(/^v\d+:([\s\S]*)$/)
    if (versionMatch) body = versionMatch[1]
    const cacheVarNames = BILLING_CACHE_VAR_MAP.map((cv) => cv.exprVar)
    const optCacheStr = cacheVarNames
      .map((v) => `(?:\\s*\\+\\s*${v}\\s*\\*\\s*([\\d.eE+-]+))?`)
      .join('')

    const bodyPat = `p\\s*\\*\\s*([\\d.eE+-]+)\\s*\\+\\s*c\\s*\\*\\s*([\\d.eE+-]+)${optCacheStr}`

    const singleRe = new RegExp(`^tier\\("([^"]*)",\\s*${bodyPat}\\)$`)
    const simple = body.match(singleRe)
    if (simple) {
      const tier: Record<string, unknown> = {
        conditions: [],
        input_unit_cost: Number(simple[2]),
        output_unit_cost: Number(simple[3]),
        label: simple[1],
      }
      BILLING_CACHE_VAR_MAP.forEach((cv, i) => {
        const val = simple[4 + i]
        if (val != null) tier[cv.field] = Number(val)
      })
      return normalizeVisualConfig({
        tiers: [normalizeVisualTier(tier as Partial<VisualTier>)],
      })
    }

    const condGroup =
      `((?:(?:p|c|len)\\s*(?:<|<=|>|>=)\\s*[\\d.eE+]+)` +
      `(?:\\s*&&\\s*(?:p|c|len)\\s*(?:<|<=|>|>=)\\s*[\\d.eE+]+)*)`
    const tierRe = new RegExp(
      `(?:${condGroup}\\s*\\?\\s*)?tier\\("([^"]*)",\\s*${bodyPat}\\)`,
      'g'
    )
    const tiers: VisualTier[] = []
    let match: RegExpExecArray | null
    while ((match = tierRe.exec(body)) !== null) {
      const condStr = match[1] || ''
      const conditions: TierConditionInput[] = []
      if (condStr) {
        for (const cp of condStr.split(/\s*&&\s*/)) {
          const cm = cp.trim().match(/^(p|c|len)\s*(<|<=|>|>=)\s*([\d.eE+]+)$/)
          if (cm) {
            conditions.push({
              var: cm[1] as TierConditionInput['var'],
              op: cm[2] as TierConditionInput['op'],
              value: Number(cm[3]),
            })
          }
        }
      }
      const tier: Record<string, unknown> = {
        conditions,
        input_unit_cost: Number(match[3]),
        output_unit_cost: Number(match[4]),
        label: match[2],
      }
      const m = match
      BILLING_CACHE_VAR_MAP.forEach((cv, i) => {
        const val = m[5 + i]
        if (val != null) tier[cv.field] = Number(val)
      })
      tiers.push(normalizeVisualTier(tier as Partial<VisualTier>))
    }
    if (tiers.length === 0) return null

    const cfg = normalizeVisualConfig({ tiers })
    const regenerated = generateExprFromVisualConfig(cfg)
    if (regenerated.replaceAll(/\s+/g, '') !== body.replaceAll(/\s+/g, '')) {
      return null
    }
    return cfg
  } catch {
    return null
  }
}

// ---------------------------------------------------------------------------
// Local cost evaluator (for the estimator preview)
// ---------------------------------------------------------------------------

const ESTIMATOR_VARS = [
  { var: 'cr', stateKey: 'cacheReadTokens' },
  { var: 'cc', stateKey: 'cacheCreateTokens' },
  { var: 'cc1h', stateKey: 'cacheCreate1hTokens' },
  { var: 'cc12h', stateKey: 'cacheCreate12hTokens' },
  { var: 'img', stateKey: 'imageTokens' },
  { var: 'img_cr', stateKey: 'imageCacheTokens' },
  { var: 'img_o', stateKey: 'imageOutputTokens' },
  { var: 'ai', stateKey: 'audioInputTokens' },
  { var: 'ao', stateKey: 'audioOutputTokens' },
] as const

export type ExtraTokenValues = Record<
  Exclude<(typeof ESTIMATOR_VARS)[number]['stateKey'], 'imageCacheTokens'>,
  number
> & { imageCacheTokens?: number }

export type ImageCountValues = {
  inputImages: number
  outputImages: number
  largeOutputImages: number
}

export type EvalResult = {
  cost: number
  matchedTier: string
  error: string | null
  billingUnit?: 'token' | 'request'
}

export function evalExprLocally(
  exprStr: string,
  promptTokens: number,
  completionTokens: number,
  extraTokenValues: ExtraTokenValues,
  contextOrParams: BillingSimulationContext | Record<string, unknown> = {},
  imageCounts?: ImageCountValues
): EvalResult {
  if (!exprStr.trim()) return { cost: 0, matchedTier: '', error: null }
  const isContext = ['tokens', 'request', 'usage', 'now', 'imageCount'].some(
    (key) => Object.hasOwn(contextOrParams, key)
  )
  const context: BillingSimulationContext = isContext
    ? (contextOrParams as BillingSimulationContext)
    : { request: { body: contextOrParams }, now: new Date() }
  const result = evaluateBillingExpression(exprStr, {
    ...context,
    tokens: {
      ...buildEstimatorTokens(
        promptTokens,
        completionTokens,
        extraTokenValues,
        exprStr
      ),
      ...context?.tokens,
      ...(imageCounts
        ? {
            in_img: imageCounts.inputImages,
            out_img: imageCounts.outputImages,
            out_img_large: imageCounts.largeOutputImages,
          }
        : {}),
    },
  })
  if (result.status !== 'success') {
    return { cost: 0, matchedTier: '', error: result.diagnostic.detail }
  }
  return {
    cost: result.cost,
    matchedTier: result.matchedTier,
    error: null,
    ...(result.billingUnit === 'request'
      ? { billingUnit: result.billingUnit }
      : {}),
  }
}

export function buildEstimatorTokens(
  promptTokens: number,
  completionTokens: number,
  extraTokenValues: ExtraTokenValues,
  exprStr: string
): Partial<Record<TokenVariable, number>> {
  // Like backend token normalization, a long-lived cache write without its
  // own price joins cc at a fixed multiple. With cc unpriced it stays free.
  const compiled = compileBillingExpression(exprStr)
  const usedVars: ReadonlySet<string> =
    compiled.status === 'ready' ? compiled.variables : new Set()
  let cacheCreateTokens = extraTokenValues.cacheCreateTokens
  if (usedVars.has('cc') && !usedVars.has('cc1h')) {
    cacheCreateTokens +=
      extraTokenValues.cacheCreate1hTokens * CLAUDE_CACHE_CREATION_1H_MULTIPLIER
  }
  if (usedVars.has('cc') && !usedVars.has('cc12h')) {
    cacheCreateTokens +=
      extraTokenValues.cacheCreate12hTokens *
      OPENAI_CACHE_CREATION_12H_MULTIPLIER
  }
  return {
    p: promptTokens,
    c: completionTokens,
    len:
      promptTokens +
      extraTokenValues.cacheReadTokens +
      (extraTokenValues.imageCacheTokens ?? 0) +
      extraTokenValues.imageTokens +
      extraTokenValues.audioInputTokens +
      extraTokenValues.cacheCreateTokens +
      extraTokenValues.cacheCreate1hTokens +
      extraTokenValues.cacheCreate12hTokens,
    ...Object.fromEntries(
      ESTIMATOR_VARS.map((field) => [
        field.var,
        extraTokenValues[field.stateKey] ?? 0,
      ])
    ),
    cc: cacheCreateTokens,
  }
}

function stripExpressionVersion(exprStr: string): string {
  const versionMatch = exprStr.trim().match(/^v\d+:([\s\S]*)$/)
  return (versionMatch?.[1] ?? exprStr).trim()
}

function stripOuterParentheses(exprStr: string): string {
  let body = exprStr.trim()
  while (body.startsWith('(') && body.endsWith(')')) {
    let depth = 0
    let quote = ''
    let enclosesWholeExpression = true
    for (let index = 0; index < body.length; index += 1) {
      const char = body[index]
      const previous = index > 0 ? body[index - 1] : ''
      if (quote) {
        if (char === quote && previous !== '\\') quote = ''
        continue
      }
      if (char === '"' || char === "'") {
        quote = char
        continue
      }
      if (char === '(') depth += 1
      if (char === ')') depth -= 1
      if (depth === 0 && index < body.length - 1) {
        enclosesWholeExpression = false
        break
      }
    }
    if (!enclosesWholeExpression) break
    body = body.slice(1, -1).trim()
  }
  return body
}

type TernaryParts = {
  condition: string
  whenTrue: string
  whenFalse: string
}

function splitTopLevelTernary(exprStr: string): TernaryParts | null {
  const body = stripOuterParentheses(exprStr)
  let depth = 0
  let quote = ''
  let questionIndex = -1
  let nestedTernaries = 0

  for (let index = 0; index < body.length; index += 1) {
    const char = body[index]
    const previous = index > 0 ? body[index - 1] : ''
    if (quote) {
      if (char === quote && previous !== '\\') quote = ''
      continue
    }
    if (char === '"' || char === "'") {
      quote = char
      continue
    }
    if (char === '(') {
      depth += 1
      continue
    }
    if (char === ')') {
      depth -= 1
      continue
    }
    if (depth !== 0) continue
    if (char === '?') {
      if (questionIndex < 0) {
        questionIndex = index
      } else {
        nestedTernaries += 1
      }
      continue
    }
    if (char !== ':' || questionIndex < 0) continue
    if (nestedTernaries > 0) {
      nestedTernaries -= 1
      continue
    }
    return {
      condition: body.slice(0, questionIndex).trim(),
      whenTrue: body.slice(questionIndex + 1, index).trim(),
      whenFalse: body.slice(index + 1).trim(),
    }
  }
  return null
}

type VideoTierCost = {
  tier: string
  unitCost: number
}

function parseVideoTierCost(exprStr: string): VideoTierCost | null {
  const match = stripOuterParentheses(exprStr).match(
    /^tier\(\s*"([^"]+)"\s*,\s*c\s*\*\s*([\d.eE+-]+)\s*\)$/
  )
  if (!match) return null
  const unitCost = Number(match[2])
  if (!Number.isFinite(unitCost) || unitCost < 0) return null
  return { tier: match[1], unitCost }
}

function parseVideoInputBranches(
  exprStr: string
): Omit<VideoPricingRow, 'resolution'> | null {
  const parts = splitTopLevelTernary(exprStr)
  if (!parts) return null
  if (!/^param\(\s*"input_has_video"\s*\)\s*==\s*true$/.test(parts.condition)) {
    return null
  }
  const withVideo = parseVideoTierCost(parts.whenTrue)
  const withoutVideo = parseVideoTierCost(parts.whenFalse)
  if (!withVideo || !withoutVideo) return null
  return {
    withVideoTier: withVideo.tier,
    withoutVideoTier: withoutVideo.tier,
    withVideoUnitCost: withVideo.unitCost,
    withoutVideoUnitCost: withoutVideo.unitCost,
  }
}

function formatUnitCost(value: number): string {
  return Number.isFinite(value) ? String(value) : '0'
}

function generateVideoInputBranches(row: VideoPricingRow): string {
  return `param("input_has_video") == true ? tier("${row.withVideoTier}", c * ${formatUnitCost(row.withVideoUnitCost)}) : tier("${row.withoutVideoTier}", c * ${formatUnitCost(row.withoutVideoUnitCost)})`
}

export function generateExprFromVideoPricingConfig(
  config: VideoPricingConfig | null | undefined
): string {
  if (!config || config.rows.length === 0) return ''
  const explicitRows = config.rows.filter((row) => row.resolution !== null)
  const fallbackRow = config.rows.find((row) => row.resolution === null)
  if (!fallbackRow) return ''

  let expression = generateVideoInputBranches(fallbackRow)
  for (let index = explicitRows.length - 1; index >= 0; index -= 1) {
    const row = explicitRows[index]
    expression = `param("resolution") == "${row.resolution}" ? (${generateVideoInputBranches(row)}) : ${expression}`
  }
  return expression
}

// 视频矩阵按节点和精确数值比较，忽略源码位置、等价括号及同值数字的写法差异。
function hasSameVideoPricingStructure(
  left: ExpressionNode,
  right: ExpressionNode
): boolean {
  switch (left.kind) {
    case 'literal':
      return right.kind === 'literal' && left.value === right.value
    case 'variable':
      return right.kind === 'variable' && left.name === right.name
    case 'call':
      return (
        right.kind === 'call' &&
        left.name === right.name &&
        left.args.length === right.args.length &&
        left.args.every((arg, index) =>
          hasSameVideoPricingStructure(arg, right.args[index])
        )
      )
    case 'binary':
      return (
        right.kind === 'binary' &&
        left.operator === right.operator &&
        hasSameVideoPricingStructure(left.left, right.left) &&
        hasSameVideoPricingStructure(left.right, right.right)
      )
    case 'conditional':
      return (
        right.kind === 'conditional' &&
        hasSameVideoPricingStructure(left.condition, right.condition) &&
        hasSameVideoPricingStructure(left.yes, right.yes) &&
        hasSameVideoPricingStructure(left.no, right.no)
      )
    default:
      return false
  }
}

export function tryParseVideoPricingConfig(
  exprStr: string | null | undefined
): VideoPricingConfig | null {
  if (!exprStr) return null
  const { billingExpr } = splitBillingExprAndRequestRules(exprStr)
  const body = stripOuterParentheses(stripExpressionVersion(billingExpr))
  const rows: VideoPricingRow[] = []
  let remaining = body

  while (true) {
    const parts = splitTopLevelTernary(remaining)
    if (!parts) return null
    const resolutionMatch = parts.condition.match(
      /^param\(\s*"resolution"\s*\)\s*==\s*"([^"]+)"$/
    )
    if (!resolutionMatch) {
      const fallback = parseVideoInputBranches(remaining)
      if (!fallback) return null
      rows.push({ resolution: null, ...fallback })
      break
    }

    const branch = parseVideoInputBranches(parts.whenTrue)
    if (!branch) return null
    rows.push({ resolution: resolutionMatch[1], ...branch })
    remaining = parts.whenFalse
  }

  const config = { rows }
  const regenerated = generateExprFromVideoPricingConfig(config)
  const normalize = (value: string) =>
    stripOuterParentheses(value).replaceAll(/\s+/g, '')
  if (normalize(regenerated) === normalize(body)) return config

  // 保留已有识别路径；仅在结构完全一致时接纳原先因格式差异被拒绝的表达式。
  const original = compileBillingExpression(body)
  const generated = compileBillingExpression(regenerated)
  if (original.status !== 'ready' || generated.status !== 'ready') return null
  return hasSameVideoPricingStructure(original.ast, generated.ast)
    ? config
    : null
}

function parsePerSecondVideoTier(
  exprStr: string
): Omit<PerSecondVideoPricingRow, 'resolution'> | null {
  const match = stripOuterParentheses(exprStr).match(
    /^tier\(\s*"([^"]+)"\s*,\s*fixed\(\s*param\(\s*"duration"\s*\)\s*\*\s*([\d.eE+-]+)\s*\)\s*\)$/
  )
  if (!match) return null
  const pricePerSecond = Number(match[2])
  if (!Number.isFinite(pricePerSecond) || pricePerSecond < 0) return null
  return { tier: match[1], pricePerSecond }
}

export function generateExprFromPerSecondVideoPricingConfig(
  config: PerSecondVideoPricingConfig | null | undefined
): string {
  if (!config || config.rows.length === 0) return ''
  const rows = config.rows.filter(
    (row) => row.resolution.trim() !== '' && row.tier.trim() !== ''
  )
  if (rows.length !== config.rows.length) return ''

  const buildTier = (row: PerSecondVideoPricingRow) =>
    `tier("${row.tier}", fixed(param("duration") * ${formatUnitCost(row.pricePerSecond)}))`
  const fallbackRow = rows.at(-1)
  if (!fallbackRow) return ''
  let expression = buildTier(fallbackRow)
  for (let index = rows.length - 2; index >= 0; index -= 1) {
    const row = rows[index]
    expression = `param("resolution") == "${row.resolution}" ? ${buildTier(row)} : ${expression}`
  }
  return expression
}

export function tryParsePerSecondVideoPricingConfig(
  exprStr: string | null | undefined
): PerSecondVideoPricingConfig | null {
  if (!exprStr) return null
  const { billingExpr } = splitBillingExprAndRequestRules(exprStr)
  const body = stripOuterParentheses(stripExpressionVersion(billingExpr))
  const rows: PerSecondVideoPricingRow[] = []
  let remaining = body

  while (true) {
    const parts = splitTopLevelTernary(remaining)
    if (!parts) {
      const fallback = parsePerSecondVideoTier(remaining)
      if (!fallback) return null
      rows.push({ resolution: fallback.tier, ...fallback })
      break
    }
    const resolutionMatch = parts.condition.match(
      /^param\(\s*"resolution"\s*\)\s*==\s*"([^"]+)"$/
    )
    const tier = parsePerSecondVideoTier(parts.whenTrue)
    if (!resolutionMatch || !tier) return null
    rows.push({ resolution: resolutionMatch[1], ...tier })
    remaining = parts.whenFalse
  }

  if (new Set(rows.map((row) => row.resolution)).size !== rows.length) {
    return null
  }
  const config = { rows }
  const normalize = (value: string) =>
    stripOuterParentheses(value).replaceAll(/\s+/g, '')
  return normalize(generateExprFromPerSecondVideoPricingConfig(config)) ===
    normalize(body)
    ? config
    : null
}

export function generateExprFromSeedreamPricingConfig(
  config: SeedreamPricingConfig | null | undefined
): string {
  if (!config) return ''
  if (config.variant === 'lite') {
    return `tier("seedream_5_lite", fixed(out_img * ${formatUnitCost(config.outputImagePrice)}))`
  }
  const generation = `tier("seedream_5_pro_generation", fixed(max(in_img - 1, 0) * ${formatUnitCost(config.inputImagePrice)} + (out_img - out_img_large) * ${formatUnitCost(config.outputImagePrice)} + out_img_large * ${formatUnitCost(config.largeOutputImagePrice)}))`
  if (!config.layerDecomposition) {
    return `tier("seedream_5_pro", fixed(max(in_img - 1, 0) * ${formatUnitCost(config.inputImagePrice)} + (out_img - out_img_large) * ${formatUnitCost(config.outputImagePrice)} + out_img_large * ${formatUnitCost(config.largeOutputImagePrice)}))`
  }
  const layer = `tier("seedream_5_pro_layer", fixed(max(in_img - 1, 0) * ${formatUnitCost(config.layerDecomposition.inputImagePrice)} + (out_img - out_img_large) * ${formatUnitCost(config.layerDecomposition.outputImagePrice)} + out_img_large * ${formatUnitCost(config.layerDecomposition.largeOutputImagePrice)}))`
  return `param("layer_decomposition") == true ? ${layer} : ${generation}`
}

export function tryParseSeedreamPricingConfig(
  exprStr: string | null | undefined
): SeedreamPricingConfig | null {
  if (!exprStr) return null
  const { billingExpr } = splitBillingExprAndRequestRules(exprStr)
  const body = stripOuterParentheses(stripExpressionVersion(billingExpr))
  const numberPattern = '([\\d.eE+-]+)'
  const liteMatch = body.match(
    new RegExp(
      `^tier\\("seedream_5_lite",\\s*fixed\\(out_img\\s*\\*\\s*${numberPattern}\\)\\)$`
    )
  )
  if (liteMatch) {
    const outputImagePrice = Number(liteMatch[1])
    if (Number.isFinite(outputImagePrice) && outputImagePrice >= 0) {
      return { variant: 'lite', outputImagePrice }
    }
  }

  const compiled = compileBillingExpression(body)
  if (compiled.status !== 'ready') return null
  const node = compiled.ast
  if (node.kind === 'conditional') {
    // 仅识别明确的图层开关；其它条件不能被展示成这两种业务价格。
    const condition = node.condition
    if (
      condition.kind !== 'binary' ||
      condition.operator !== '==' ||
      condition.left.kind !== 'call' ||
      condition.left.name !== 'param' ||
      condition.left.args[0]?.kind !== 'literal' ||
      condition.left.args[0].value !== 'layer_decomposition' ||
      condition.right.kind !== 'literal' ||
      condition.right.value !== true
    ) {
      return null
    }
    const layer = parseSeedreamProPrices(node.yes, body)
    const generation = parseSeedreamProPrices(node.no, body)
    if (!layer || !generation) return null
    return { variant: 'pro', ...generation, layerDecomposition: layer }
  }
  const pro = parseSeedreamProPrices(node, body)
  return pro ? { variant: 'pro', ...pro } : null
}

function parseSeedreamProPrices(node: ExpressionNode, source: string) {
  if (node.kind !== 'call' || node.name !== 'tier') return null
  const fixed = node.args[1]
  if (fixed?.kind !== 'call' || fixed.name !== 'fixed') return null
  const amount = fixed.args[0]
  if (!amount) return null
  const body = stripOuterParentheses(source.slice(amount.start, amount.end))
  const numberPattern = '([\\d.eE+-]+)'
  const proMatch = body.match(
    new RegExp(
      `^max\\(\\s*in_img\\s*-\\s*1,\\s*0\\s*\\)\\s*\\*\\s*${numberPattern}\\s*\\+\\s*\\(\\s*out_img\\s*-\\s*out_img_large\\s*\\)\\s*\\*\\s*${numberPattern}\\s*\\+\\s*out_img_large\\s*\\*\\s*${numberPattern}$`
    )
  )
  if (!proMatch) return null
  const inputImagePrice = Number(proMatch[1])
  const outputImagePrice = Number(proMatch[2])
  const largeOutputImagePrice = Number(proMatch[3])
  if (
    ![inputImagePrice, outputImagePrice, largeOutputImagePrice].every(
      (value) => Number.isFinite(value) && value >= 0
    )
  ) {
    return null
  }
  return {
    inputImagePrice,
    outputImagePrice,
    largeOutputImagePrice,
  }
}

export function exprUsesExtraVars(exprStr: string): boolean {
  if (!exprStr) return false
  const compiled = compileBillingExpression(exprStr)
  if (compiled.status !== 'ready') return false
  return ESTIMATOR_VARS.some((field) => compiled.variables.has(field.var))
}
