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
import type { TFunction } from 'i18next'

import type { StatusBadgeProps } from '@/components/status-badge'
import {
  BILLING_PRICING_VARS,
  normalizeTierLabel,
  parseTiersFromExpr,
  splitBillingExprAndRequestRules,
  type ParsedTier,
} from '@/features/pricing/lib/billing-expr'
import {
  tryParsePerSecondVideoPricingConfig,
  tryParseSeedreamPricingConfig,
  tryParseVideoPricingConfig,
} from '@/features/pricing/lib/tier-expr'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'
import { translateServerText } from '@/lib/server-error-message'

import type { UsageLog } from '../data/schema'
import type { LogOtherData, SeedanceTaskLog } from '../types'

export { normalizeTierLabel }

export function getReasoningEffortVariant(
  effort: string | undefined
): StatusBadgeProps['variant'] {
  switch (effort?.trim().toLowerCase()) {
    case 'max':
    case 'xhigh':
    case 'high':
      return 'orange'
    case 'medium':
      return 'yellow'
    case 'low':
    case 'minimal':
      return 'green'
    default:
      return 'grey'
  }
}

const PARAM_OVERRIDE_ACTION_MAP: Record<string, string> = {
  set: 'Set',
  delete: 'Delete',
  copy: 'Copy',
  move: 'Move',
  append: 'Append',
  prepend: 'Prepend',
  trim_prefix: 'Trim Prefix',
  trim_suffix: 'Trim Suffix',
  ensure_prefix: 'Ensure Prefix',
  ensure_suffix: 'Ensure Suffix',
  trim_space: 'Trim Space',
  to_lower: 'To Lower',
  to_upper: 'To Upper',
  replace: 'Replace',
  regex_replace: 'Regex Replace',
  set_header: 'Set Header',
  delete_header: 'Delete Header',
  copy_header: 'Copy Header',
  move_header: 'Move Header',
  pass_headers: 'Pass Headers',
  sync_fields: 'Sync Fields',
  return_error: 'Return Error',
}

/**
 * Get localized label for a param override action
 */
export function getParamOverrideActionLabel(
  action: string,
  t: (key: string) => string
): string {
  const key = PARAM_OVERRIDE_ACTION_MAP[action.toLowerCase()]
  return key ? t(key) : action
}

/**
 * Parse a param override audit line into action and content
 */
export function parseAuditLine(
  line: string
): { action: string; content: string } | null {
  if (typeof line !== 'string') return null
  const firstSpace = line.indexOf(' ')
  if (firstSpace <= 0) return { action: line, content: line }
  return {
    action: line.slice(0, firstSpace),
    content: line.slice(firstSpace + 1),
  }
}

/**
 * Check if the log is a violation fee log
 */
export function isViolationFeeLog(other: LogOtherData | null): boolean {
  if (!other) return false
  return (
    other.violation_fee === true ||
    Boolean(other.violation_fee_code) ||
    Boolean(other.violation_fee_marker)
  )
}

function isPositiveFiniteNumber(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value) && value > 0
}

function hasLegacySearchSurcharge(
  enabled: boolean | undefined,
  count: number | undefined,
  price: number | undefined
): boolean {
  return (
    enabled === true &&
    isPositiveFiniteNumber(count) &&
    isPositiveFiniteNumber(price)
  )
}

/**
 * Check whether a consume log includes an actual tool-call surcharge.
 * Structured surcharge items cover current logs, while the legacy fields keep
 * historical Web Search, File Search, and Image Generation logs visible.
 */
export function hasToolSurcharge(other: LogOtherData | null): boolean {
  if (!other) return false

  const hasStructuredSurcharge =
    Array.isArray(other.tool_surcharges) &&
    other.tool_surcharges.some(
      (item) =>
        typeof item?.name === 'string' &&
        item.name.trim() !== '' &&
        isPositiveFiniteNumber(item.count) &&
        isPositiveFiniteNumber(item.price)
    )
  if (hasStructuredSurcharge) return true

  if (
    hasLegacySearchSurcharge(
      other.web_search,
      other.web_search_call_count,
      other.web_search_price
    )
  ) {
    return true
  }

  if (
    hasLegacySearchSurcharge(
      other.file_search,
      other.file_search_call_count,
      other.file_search_price
    )
  ) {
    return true
  }

  return (
    other.image_generation_call === true &&
    isPositiveFiniteNumber(other.image_generation_call_price)
  )
}

/**
 * Parse the 'other' field from JSON string to object
 */
export function parseLogOther(other: string): LogOtherData | null {
  if (!other) return null
  try {
    return JSON.parse(other) as LogOtherData
  } catch (error) {
    // eslint-disable-next-line no-console
    console.error('Failed to parse log other field:', error)
    return null
  }
}

export interface TaskSettlementSummary {
  preConsumedQuota: number
  actualQuota: number
  deltaQuota: number
}

export type TaskBillingEvent =
  | 'pre_consumed'
  | 'additional_charge'
  | 'refunded_difference'

/**
 * 识别异步任务结算日志。结算差额由预扣和实际费用计算，避免把日志行的
 * 绝对值退款金额误认为正向扣费。
 */
export function getTaskSettlementSummary(
  log: Pick<UsageLog, 'type' | 'quota'>,
  other: LogOtherData | null
): TaskSettlementSummary | null {
  const preConsumedQuota = other?.pre_consumed_quota
  const actualQuota = other?.actual_quota
  const hasStructuredSettlement =
    preConsumedQuota !== undefined || actualQuota !== undefined
  if (hasStructuredSettlement) {
    if (
      typeof preConsumedQuota !== 'number' ||
      !Number.isFinite(preConsumedQuota) ||
      preConsumedQuota < 0 ||
      typeof actualQuota !== 'number' ||
      !Number.isFinite(actualQuota) ||
      actualQuota < 0
    ) {
      return null
    }

    return {
      preConsumedQuota,
      actualQuota,
      deltaQuota: actualQuota - preConsumedQuota,
    }
  }

  const isFullTaskRefund =
    log.type === 6 &&
    Boolean(other?.task_id) &&
    Number.isFinite(log.quota) &&
    log.quota >= 0
  if (!isFullTaskRefund) {
    return null
  }

  return {
    preConsumedQuota: log.quota,
    actualQuota: 0,
    deltaQuota: -log.quota,
  }
}

/**
 * Identify the user-facing billing event for an asynchronous task log.
 * The numeric log type remains the accounting contract; this is display-only.
 */
export function getTaskBillingEvent(
  log: Pick<UsageLog, 'type' | 'quota'>,
  other: LogOtherData | null
): TaskBillingEvent | null {
  const isTaskLog = other?.is_task === true || Boolean(other?.task_id)
  if (!isTaskLog) return null

  const hasPreConsumedQuota = Object.hasOwn(other ?? {}, 'pre_consumed_quota')
  const hasActualQuota = Object.hasOwn(other ?? {}, 'actual_quota')

  if (hasPreConsumedQuota || hasActualQuota) {
    const settlement = getTaskSettlementSummary(log, other)
    if (settlement) {
      if (log.type === 2 && settlement.deltaQuota > 0) {
        return 'additional_charge'
      }
      if (log.type === 6 && settlement.deltaQuota < 0) {
        return 'refunded_difference'
      }
    }
    return null
  }

  if (!hasPreConsumedQuota && !hasActualQuota) {
    if (log.type === 2) return 'pre_consumed'
  }

  return null
}

export function getTaskBillingEventLabelKey(event: TaskBillingEvent): string {
  switch (event) {
    case 'pre_consumed':
      return 'Pre-consumed quota'
    case 'additional_charge':
      return 'Additional charge difference'
    case 'refunded_difference':
      return 'Refunded difference'
  }
}

/**
 * Get time color based on duration (in seconds)
 */
export function getTimeColor(
  seconds: number
): 'success' | 'warning' | 'danger' {
  if (seconds < 10) return 'success'
  if (seconds < 30) return 'warning'
  return 'danger'
}

/**
 * Get first-response-token color based on latency (in seconds)
 */
export function getFirstResponseTimeColor(
  seconds: number
): 'success' | 'warning' | 'danger' {
  if (seconds < 5) return 'success'
  if (seconds < 10) return 'warning'
  return 'danger'
}

/**
 * Get throughput color based on generated tokens per second
 */
export function getThroughputColor(
  tokensPerSecond: number
): 'success' | 'warning' | 'danger' {
  if (tokensPerSecond >= 30) return 'success'
  if (tokensPerSecond >= 15) return 'warning'
  return 'danger'
}

/**
 * Get response color using throughput only when enough output tokens exist.
 */
export function getResponseTimeColor(
  seconds: number,
  completionTokens: number
): 'success' | 'warning' | 'danger' {
  if (completionTokens < 100 || seconds <= 0) return getTimeColor(seconds)
  return getThroughputColor(completionTokens / seconds)
}

/**
 * Format model name with mapping indicator
 */
export function formatModelName(log: UsageLog): {
  name: string
  isMapped: boolean
  actualModel?: string
  responseModel?: LogOtherData['response_model']
} {
  const other = parseLogOther(log.other)
  const isMapped = !!(
    other?.is_model_mapped &&
    other?.upstream_model_name &&
    other.upstream_model_name !== ''
  )

  return {
    name: log.model_name,
    isMapped,
    actualModel: isMapped ? other.upstream_model_name : undefined,
    responseModel: other?.response_model,
  }
}

/**
 * Decode a base64-encoded billing expression. Safely returns an empty string
 * when the input is missing or malformed (e.g. legacy logs without expr_b64).
 */
export function decodeBillingExprB64(exprB64: string | undefined): string {
  if (!exprB64) return ''
  try {
    const binaryString =
      typeof window !== 'undefined'
        ? window.atob(exprB64)
        : Buffer.from(exprB64, 'base64').toString('binary')
    const bytes = new Uint8Array(binaryString.length)

    for (let i = 0; i < binaryString.length; i++) {
      bytes[i] = binaryString.charCodeAt(i)
    }

    if (typeof TextDecoder !== 'undefined') {
      return new TextDecoder().decode(bytes)
    }

    return decodeURIComponent(
      Array.prototype.map
        .call(bytes, (byte: number) => `%${byte.toString(16).padStart(2, '0')}`)
        .join('')
    )
  } catch {
    return ''
  }
}

/**
 * Resolve which parsed tier corresponds to the matched_tier label in a log
 * entry. Missing or unknown labels do not fall back to another tier because
 * that would display guessed unit prices.
 */
export function resolveMatchedTier(
  tiers: ParsedTier[],
  matchedLabel: string | undefined
): ParsedTier | null {
  if (tiers.length === 0) return null
  if (!matchedLabel) return null
  const found = tiers.find((tier) => {
    const l1 = normalizeTierLabel(tier.label)
    const l2 = normalizeTierLabel(matchedLabel)
    return l1 === l2 && l1 !== ''
  })
  return found || null
}

/**
 * Render the unit price stored in a Seedance task log. Older entries may only
 * carry the billing expression and matched tier, so keep the expression
 * fallback when the normalized model price is unavailable.
 */
export function formatSeedanceModelPrice(log: SeedanceTaskLog): string {
  if ((log.model_price ?? 0) > 0) {
    return formatBillingCurrencyFromUSD(log.model_price ?? 0, {
      digitsLarge: 4,
      digitsSmall: 6,
    })
  }

  if (!log.expr_b64 || !log.matched_tier) return '-'
  const expr = decodeBillingExprB64(log.expr_b64)
  if (!expr) return '-'

  try {
    const videoConfig = tryParseVideoPricingConfig(expr)
    if (videoConfig) {
      const row =
        videoConfig.rows.find((item) => item.resolution === log.resolution) ??
        videoConfig.rows.find((item) => item.resolution === null)
      if (row) {
        const price = log.input_has_video
          ? row.withVideoUnitCost
          : row.withoutVideoUnitCost
        return formatBillingCurrencyFromUSD(price, {
          digitsLarge: 4,
          digitsSmall: 6,
        })
      }
    }

    const perSecondConfig = tryParsePerSecondVideoPricingConfig(expr)
    if (perSecondConfig) {
      const row = perSecondConfig.rows.find(
        (item) => item.resolution === log.resolution
      )
      if (row) {
        return `${formatBillingCurrencyFromUSD(row.pricePerSecond, {
          digitsLarge: 4,
          digitsSmall: 6,
        })}/s`
      }
    }

    const tier = resolveMatchedTier(parseTiersFromExpr(expr), log.matched_tier)
    if (!tier) return '-'
    const prices = [tier.inputPrice, tier.outputPrice]
      .map((value) => Number(value))
      .filter((value) => value > 0)
      .map((value) =>
        formatBillingCurrencyFromUSD(value, {
          digitsLarge: 4,
          digitsSmall: 6,
        })
      )
    return prices.length > 0 ? prices.join(' / ') : '-'
  } catch {
    return '-'
  }
}

/**
 * Tiered pricing summary derived from an `other` log payload using the
 * billing-expression library. Returns null when the entry is not a tiered
 * billing log or the expression failed to parse.
 */
export interface TieredBillingSummary {
  tiers: ParsedTier[]
  tier: ParsedTier
  priceEntries: Array<{
    field: string
    shortLabel: string
    price: number
    unit?: 'request' | 'image'
  }>
}

/**
 * Whether the request payload reports any cache-related token usage. Used to
 * suppress cache pricing rows from the tiered breakdown when the request did
 * not exercise the cache path.
 */
export function hasAnyCacheTokens(
  other: LogOtherData | null | undefined
): boolean {
  if (!other) return false
  return (
    (other.cache_tokens || 0) > 0 ||
    (other.image_cache_tokens || 0) > 0 ||
    (other.cache_creation_tokens || 0) > 0 ||
    (other.cache_creation_tokens_5m || 0) > 0 ||
    (other.cache_creation_tokens_1h || 0) > 0 ||
    (other.cache_creation_tokens_12h || 0) > 0
  )
}

/**
 * 根据实际缓存 Token 判断普通按 Token 计费应展示的缓存价格项。
 * 聚合写入量扣除 5m/1h 分段后仍有剩余时，才额外展示普通写入价格。
 */
export function getCachePricingUsage(other: LogOtherData | null | undefined): {
  read: boolean
  creation: boolean
  creation5m: boolean
  creation1h: boolean
} {
  const creationTokens = Math.max(other?.cache_creation_tokens || 0, 0)
  const creation5mTokens = Math.max(other?.cache_creation_tokens_5m || 0, 0)
  const creation1hTokens = Math.max(other?.cache_creation_tokens_1h || 0, 0)

  return {
    read: (other?.cache_tokens || 0) > 0,
    creation: creationTokens > creation5mTokens + creation1hTokens,
    creation5m: creation5mTokens > 0,
    creation1h: creation1hTokens > 0,
  }
}

export function getTieredBillingSummary(
  other: LogOtherData | null
): TieredBillingSummary | null {
  if (!other || other.billing_mode !== 'tiered_expr') return null
  const exprStr = decodeBillingExprB64(other.expr_b64)
  if (!exprStr) return null
  const tiers = parseTiersFromExpr(
    splitBillingExprAndRequestRules(exprStr).billingExpr
  )
  const tier = resolveMatchedTier(tiers, other.matched_tier)
  if (
    other.billing_unit === 'request' &&
    typeof other.fixed_price === 'number' &&
    Number.isFinite(other.fixed_price) &&
    other.fixed_price >= 0
  ) {
    const fixedPrice = other.fixed_price
    const actualTier = tiers.find(
      (entry) =>
        normalizeTierLabel(entry.label) ===
          normalizeTierLabel(other.matched_tier) &&
        entry.billingUnit === 'request' &&
        entry.fixedPrice === fixedPrice
    ) ?? {
      label: other.matched_tier || '',
      conditions: [],
      billingUnit: 'request' as const,
      fixedPrice,
    }
    return {
      tiers,
      tier: actualTier,
      priceEntries: [
        {
          field: 'fixedPrice',
          shortLabel:
            other.image_count !== undefined ? 'Per image' : 'Per-call',
          price: fixedPrice,
          unit: other.image_count !== undefined ? 'image' : 'request',
        },
      ],
    }
  }
  if (!tier) return null
  if (tier.billingUnit === 'request' && typeof tier.fixedPrice === 'number') {
    return {
      tiers,
      tier,
      priceEntries: [
        {
          field: 'fixedPrice',
          shortLabel: tier.imageCount ? 'Per image' : 'Per-call',
          price: tier.fixedPrice,
          unit: tier.imageCount ? 'image' : 'request',
        },
      ],
    }
  }

  const cacheTokensPresent = hasAnyCacheTokens(other)

  const priceEntries: TieredBillingSummary['priceEntries'] = []
  for (const v of BILLING_PRICING_VARS) {
    if (!v.field) continue
    if (v.group === 'cache' && !cacheTokensPresent) continue
    const raw = tier[v.field as keyof ParsedTier]
    const price = Number(raw)
    if (Number.isFinite(price) && price >= 0) {
      priceEntries.push({
        field: v.field,
        shortLabel: v.shortLabel,
        price,
      })
    }
  }
  return { tiers, tier, priceEntries }
}

export function formatImageBillingLogContent(
  content: string,
  other: LogOtherData | null,
  t: TFunction
): string {
  const imageBilling = other?.image_billing
  if (!imageBilling) return content

  const inputCount = Math.max(
    0,
    Math.trunc(Number(imageBilling.input_count) || 0)
  )
  const outputCount = Math.max(
    0,
    Math.trunc(Number(imageBilling.output_count) || 0)
  )
  const largeOutputCount = Math.min(
    outputCount,
    Math.max(0, Math.trunc(Number(imageBilling.large_output_count) || 0))
  )
  const standardOutputCount = outputCount - largeOutputCount
  const fragments = content ? [content] : []

  const sizes = Array.isArray(imageBilling.output_sizes)
    ? imageBilling.output_sizes
        .filter(
          (size): size is string => typeof size === 'string' && size !== ''
        )
        .slice(0, 15)
    : []
  if (sizes.length > 0) {
    const sizeCounts = new Map<string, number>()
    for (const size of sizes) {
      sizeCounts.set(size, (sizeCounts.get(size) || 0) + 1)
    }
    const sizeSummary = Array.from(sizeCounts, ([size, count]) =>
      count > 1
        ? `${size.replaceAll('x', '×')} × ${count}`
        : size.replaceAll('x', '×')
    ).join(' / ')
    fragments.push(t('Actual size: {{sizes}}', { sizes: sizeSummary }))
  }

  if (inputCount > 0) {
    const expr = decodeBillingExprB64(other?.expr_b64)
    const seedreamConfig = tryParseSeedreamPricingConfig(expr)
    if (seedreamConfig?.variant === 'pro') {
      fragments.push(
        t('Input images: {{count}} (billed: {{billedCount}})', {
          count: inputCount,
          billedCount: Math.max(inputCount - 1, 0),
        })
      )
    } else {
      fragments.push(t('Input images: {{count}}', { count: inputCount }))
    }
  }

  fragments.push(t('Successful outputs: {{count}}', { count: outputCount }))
  if (standardOutputCount > 0) {
    fragments.push(
      t('Standard-tier billing: {{count}}', { count: standardOutputCount })
    )
  }
  if (largeOutputCount > 0) {
    fragments.push(
      t('Large-tier billing: {{count}}', { count: largeOutputCount })
    )
  }
  return fragments.join(', ')
}

/**
 * Calculate duration and return formatted result with color variant
 * @param submitTime - Submit timestamp
 * @param finishTime - Finish timestamp
 * @param unit - Unit of the timestamps ('seconds' or 'milliseconds')
 */
export function formatDuration(
  submitTime?: number,
  finishTime?: number,
  unit: 'seconds' | 'milliseconds' = 'milliseconds'
): { durationSec: number; variant: StatusBadgeProps['variant'] } | null {
  if (!submitTime || !finishTime) return null

  const durationSec =
    unit === 'milliseconds'
      ? (finishTime - submitTime) / 1000
      : finishTime - submitTime

  return { durationSec, variant: durationSec > 60 ? 'red' : 'green' }
}

/**
 * Maps a language-independent audit/login operation `action` to an i18n
 * template string (the template itself is the i18n key, with {{placeholders}}).
 *
 * The backend stores only `action` + structured `params` in `other.op`; the UI
 * renders localized content at display time so audit/login logs are fully
 * translatable instead of being frozen to whatever language was written to DB.
 */
const AUDIT_TEMPLATES: Record<string, string> = {
  'token.create': 'API token creation',
  'token.update': 'API token configuration update',
  'token.status_update': 'API token status update',
  'token.delete': 'API token deletion',
  'token.delete_batch': 'API token batch deletion',
  'token.key_view': 'API token key access',
  'token.key_view_batch': 'API token batch key access',
  'access_token.generate': 'Created an access token',
  'access_token.revoke': 'Revoked an access token',
  'access_token.rename': 'Renamed an access token',
  'access_token.update': 'Changed access token permissions',
  'user.2fa_setup': 'Started two-factor authentication setup',
  'user.2fa_enable': 'Enabled two-factor authentication',
  'user.2fa_disable_self': 'Disabled two-factor authentication',
  'user.2fa_backup_codes': 'Regenerated two-factor backup codes',
  'user.security_verify': 'Completed security verification',
  'user.password_change': 'Account password change',
  'user.binding_start': 'Account binding request',
  'user.binding_bind': 'Account binding',
  'user.binding_unbind': 'Account unlinking',
  'user.email_binding_resend': 'Email confirmation code resend',

  login: 'Logged in successfully via {{method}}',
  'agent.user_create':
    'Created managed user {{username}} (ID: {{target_user_id}})',
  // User management
  'user.create': 'Created user {{username}} (role {{role}})',
  'user.update': 'Updated user {{username}} (ID: {{id}})',
  'user.delete': 'Deleted user {{username}} (ID: {{id}})',
  'user.account_delete': 'Account deletion',
  'user.manage': 'Performed {{action}} on user {{username}} (ID: {{id}})',
  'user.agent_assign':
    'Changed agent assignment for user ID {{target_user_id}} to agent ID {{agent_id}}',
  'user.role_change': 'Changed user role from {{previous_role}} to {{role}}',
  'user.quota_add': 'Administrator increased quota by {{quota}}',
  'user.quota_subtract': 'Administrator decreased quota by {{quota}}',
  'user.quota_override': 'Administrator changed quota from {{from}} to {{to}}',
  'user.binding_clear': 'Cleared {{bindingType}} binding for user {{username}}',
  'user.2fa_disable': 'Force-disabled two-factor authentication for the user',
  'user.passkey_register': 'Registered a passkey',
  'user.passkey_delete': 'Deleted a passkey',
  'user.oauth_authorize': 'Authorized application {{client_name}}',
  'user.ark_credential_rotate':
    'Regenerated Ark AK/SK for API key {{token_id}}',
  'user.topup_complete': 'Completed top-up order for the user',
  'user.reset_passkey': 'Reset the user passkey',
  'user.oauth_unbind': 'Removed an OAuth binding for the user',
  // System settings
  'option.update': 'Updated system setting {{key}}',
  'option.passkey_domains':
    'Updated Passkey domains: removed {{domains}}; affected {{known}}; unknown {{unknown}}',
  'option.passkey_domains_confirmed':
    'Confirmed removal of Passkey domains: {{domains}}; affected {{known}}; unknown {{unknown}}',
  'option.passkey_domains_blocked':
    'Passkey domain change blocked: {{domains}}; affected {{known}}; unknown {{unknown}}',
  'option.passkey_domains_failed': 'Passkey domain update failed',
  'option.payment_compliance': 'Confirmed payment compliance',
  'option.reset_ratio': 'Reset model ratios',
  'option.clear_affinity_cache': 'Cleared channel affinity cache',
  // Usage statistics
  'usage_stats.export.channel':
    'Exported channel usage statistics ({{startDate}} to {{endDate}})',
  'usage_stats.export.summary':
    'Exported summary usage statistics ({{startDate}} to {{endDate}})',
  'usage_stats.export.user':
    'Exported user usage statistics ({{startDate}} to {{endDate}})',
  'usage_stats.rebuild':
    'Started usage statistics rebuild ({{startDate}} to {{endDate}})',
  // Custom OAuth
  'custom_oauth.create': 'Created a custom OAuth provider',
  'custom_oauth.update': 'Updated a custom OAuth provider',
  'custom_oauth.delete': 'Deleted a custom OAuth provider',
  // Performance / cache
  'performance.clear_disk_cache': 'Cleared disk cache',
  'performance.gc': 'Triggered garbage collection',
  'performance.clear_logs': 'Cleared log files',
  // Channel
  'channel.create': 'Created channel {{name}} (type {{type}}, count {{count}})',
  'channel.update': 'Updated channel {{name}} (ID: {{id}})',
  'channel.status_update': 'Updated channel status (ID: {{id}})',
  'channel.status_update_batch':
    'Batch updated channel status ({{count}}/{{total}} changed)',
  'channel.delete': 'Deleted channel {{name}} (ID: {{id}})',
  'channel.delete_batch': 'Batch deleted {{count}} channels',
  'channel.delete_disabled': 'Deleted all disabled channels ({{count}})',
  'channel.key_view': 'Viewed channel key {{name}} (ID: {{id}})',
  'channel.tag_disable': 'Disabled channels with tag {{tag}}',
  'channel.tag_enable': 'Enabled channels with tag {{tag}}',
  'channel.tag_edit': 'Edited channels with tag {{tag}}',
  'channel.tag_batch_set': 'Batch set tag for {{count}} channels',
  'channel.copy':
    'Copied channel (source ID: {{sourceId}}) to {{name}} (new ID: {{id}})',
  'channel.multi_key_manage':
    'Multi-key management {{action}} on channel (ID: {{id}})',
  'channel.upstream_apply':
    'Applied upstream model changes to channel (ID: {{id}})',
  'channel.upstream_apply_all':
    'Applied upstream model changes to {{count}} channels',
  // Redemption codes
  'redemption.create':
    'Created {{count}} redemption codes named {{name}} ({{quota}} each)',
  'redemption.update': 'Updated a redemption code',
  'redemption.delete': 'Deleted a redemption code',
  'redemption.delete_invalid': 'Deleted invalid redemption codes',
  // Prefill groups
  'prefill_group.create': 'Created a prefill group',
  'prefill_group.update': 'Updated a prefill group',
  'prefill_group.delete': 'Deleted a prefill group',
  // Vendors
  'vendor.create': 'Created a vendor',
  'vendor.update': 'Updated a vendor',
  'vendor.delete': 'Deleted a vendor',
  // Model metadata
  'model.create': 'Created a model',
  'model.update': 'Updated a model',
  'model.delete': 'Deleted a model',
  'model.sync_upstream': 'Synced upstream models',
  // Deployments
  'deployment.create': 'Created a deployment',
  'deployment.update': 'Updated a deployment',
  'deployment.delete': 'Deleted a deployment',
  // Subscriptions
  'subscription.plan_create': 'Created a subscription plan',
  'subscription.plan_update': 'Updated a subscription plan',
  'subscription.bind': 'Bound a subscription',
  'subscription.user_quota_reset':
    'Administrator reset the quota of subscription plan {{plan_title}} (ID: {{plan_id}})',
  // Logs
  'log.clear': 'Cleared historical logs',
  'log.cleanup_start': 'Log cleanup task started.',
  // Generic middleware fallback
  generic: '{{method}} {{route}}',
}

/**
 * Render a log's `other.content_parts`, which the backend stores as English
 * source keys plus params so the text follows the viewer's language. Returns
 * null for logs written before structured content, letting callers fall back
 * to the raw `content` field.
 */
export function renderLogContent(
  other: LogOtherData | null | undefined,
  t: (key: string, opts?: Record<string, unknown>) => string
): string | null {
  const parts = other?.content_parts
  if (!Array.isArray(parts) || parts.length === 0) return null
  return parts.map((part) => t(part.key, part.params)).join(', ')
}

/**
 * The token name to show for a log. A log written without a token, such as a
 * channel test, carries a name the gateway stored as an English source key.
 */
export function logTokenName(
  log: Pick<UsageLog, 'token_id' | 'token_name'>,
  t: (key: string, opts?: Record<string, unknown>) => string
): string {
  return log.token_id === 0
    ? translateServerText(t, log.token_name)
    : log.token_name
}

/**
 * Render the localized content of an operation log from its structured
 * `other.op` descriptor. Returns null when the log has no recognized action,
 * letting callers fall back to the raw `content` field.
 */
export function renderAuditContent(
  other: LogOtherData | null | undefined,
  t: (key: string, opts?: Record<string, unknown>) => string
): string | null {
  const op = other?.op
  if (!op?.action) return null
  if (
    op.action === 'redemption.delete_batch' ||
    (op.action === 'redemption.delete' &&
      other?.audit_info?.route === '/api/redemption/batch')
  ) {
    if (other?.audit_info?.success === false) {
      return t('Failed to batch delete redemption codes')
    }
    const count = op.params?.count
    if (
      typeof count === 'number' &&
      Number.isSafeInteger(count) &&
      count >= 0
    ) {
      return t('Batch deleted {{count}} redemption codes', { count })
    }
    return t('Batch deleted redemption codes (count not recorded)')
  }
  const template = AUDIT_TEMPLATES[op.action]
  if (!template) return null
  const params = (op.params ?? {}) as Record<string, unknown>
  return t(template, params)
}

/**
 * 选择管理日志的详情正文。结构化操作已经通过独立行展示本地化文案，因此隐藏
 * 英文兜底内容；额度调整备注仍作为唯一正文向用户展示。
 */
export function getManageAuditDetailsContent(
  logType: number,
  rawContent: string,
  other: LogOtherData | null | undefined
): string {
  if (logType !== 3) return rawContent

  const op = other?.op
  if (!op?.action || !AUDIT_TEMPLATES[op.action]) return rawContent
  if (!op.action.startsWith('user.quota_')) return ''

  const note = op.params?.note
  return typeof note === 'string' ? note.trim() : ''
}
