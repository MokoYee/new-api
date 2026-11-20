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
/**
 * Type definitions for usage logs
 */
import type { RequestRuleTrace } from '@/features/pricing/lib/billing-expr'
import type { PolicyEvent } from '@/features/system-settings/request-policies/api'
import type { LocalizedTextValue } from '@/lib/localized-text'

import type { UsageLog } from './data/schema'
// ============================================================================
// Log Category Types
// ============================================================================

/**
 * Log category for different log types
 */
export type LogCategory =
  | 'common'
  | 'drawing'
  | 'task'
  | 'material'
  | 'video'
  | 'seedance'
export type LogsDataScope = 'all' | 'managed' | 'self'

// ============================================================================
// Filter Types
// ============================================================================

/**
 * Common filters (shared across all log types)
 */
export interface CommonFilters {
  startTime?: Date
  endTime?: Date
  channel?: string
}

/**
 * Common logs specific filters
 */
export interface CommonLogFilters extends CommonFilters {
  model?: string
  token?: string
  group?: string
  username?: string
  userId?: number
  requestId?: string
  upstreamRequestId?: string
}

/**
 * Drawing logs specific filters
 */
export interface DrawingLogFilters extends CommonFilters {
  mjId?: string
}

/**
 * Task logs specific filters
 */
export interface TaskLogFilters extends CommonFilters {
  taskId?: string
  requestId?: string
  username?: string
  status?: TaskLogStatusFilter
}

export type TaskLogStatusFilter =
  | 'NOT_START'
  | 'SUBMITTED'
  | 'QUEUED'
  | 'IN_PROGRESS'
  | 'SUCCESS'
  | 'FAILURE'

/**
 * Material library log filters (admin only)
 */
export interface MaterialLogFilters extends CommonFilters {
  requestId?: string
  publicAssetId?: string
  username?: string
  outcome?: 'success' | 'failure'
}

/**
 * Union type for all log filters
 */
export type LogFilters =
  | CommonLogFilters
  | DrawingLogFilters
  | TaskLogFilters
  | MaterialLogFilters

// ============================================================================
// Common Logs Additional Types
// ============================================================================

/**
 * Parsed data from the 'other' field in usage logs
 */
export interface ChannelAffinityInfo {
  rule_name?: string
  selected_group?: string
  key_source?: string
  key_path?: string
  key_key?: string
  key_hint?: string
  key_fp?: string
  using_group?: string
}

export const USAGE_BILLING_PATH = {
  LOCAL: 'local',
  UPSTREAM: 'upstream',
  OPENAI: 'billing-usage-openai',
  OPENAI_ESTIMATED: 'billing-usage-openai-estimated',
  ANTHROPIC: 'billing-usage-anthropic',
  ANTHROPIC_ESTIMATED: 'billing-usage-anthropic-estimated',
  GEMINI: 'billing-usage-gemini',
  GEMINI_ESTIMATED: 'billing-usage-gemini-estimated',
} as const

export type UsageBillingPath =
  (typeof USAGE_BILLING_PATH)[keyof typeof USAGE_BILLING_PATH]

export interface ToolSurchargeItem {
  name: string
  count: number
  price: number
}

/** One change a request processing plugin made, as the log owner sees it. */
export type RequestPluginRecordChange = {
  op: string
  path: string
  /** Set for move and copy: where the value came from. */
  from?: string
  /** The new value, when it is safe to show. */
  value?: unknown
  /** Otherwise the kind of value and its length. */
  type?: string
  length?: number
  /** The channel's own settings ran later and replaced this change. */
  overridden?: boolean
}

/**
 * What a plugin did with one attachment of the request. The record never
 * holds the file's name or content.
 */
export type RequestPluginRecordAttachment = {
  kind: string
  mime: string
  /** checked, truncated (only the first part was read) or unchecked. */
  status: string
  /** Why an unchecked attachment was left out, when known. */
  reason?: string
  /** The plugin replaced the attachment's text. */
  rewritten?: boolean
}

/** What one request processing plugin did to a request, public on the log. */
export type RequestPluginRecordEntry = {
  plugin: string
  name?: LocalizedTextValue
  stage: string
  changes?: RequestPluginRecordChange[]
  more_changes?: number
  headers?: {
    set?: string[]
    remove?: string[]
    /** Header names the channel's own settings replaced afterwards. */
    overridden?: string[]
  }
  reasoning_effort?: string
  media?: {
    index: number
    from: { mime: string; bytes: number }
    to: { mime: string; bytes: number }
    lossless?: boolean
  }[]
  findings?: { category: string; count: number }[]
  notice?: LocalizedTextValue
  rejected?: { code: string }
  /** How many parts of the answer a reply check masked. */
  masked?: number
  /** The plugin could not read the request body or the answer, so it did not run. */
  unchecked?: boolean
  /** With unchecked: the audio input of a Realtime session went unchecked. */
  audio?: boolean
  /** The attachments the plugin looked at, in request order. */
  attachments?: RequestPluginRecordAttachment[]
  more_attachments?: number
}

/** The record ends with a count of the entries left out, when it was cut. */
export type RequestPluginRecordItem =
  | RequestPluginRecordEntry
  | { truncated: number }

/** One request processing run as administrators see it. */
export type RequestPluginAdminStep = {
  instance: string
  name?: string
  plugin: string
  version?: string
  stage: string
  action?: string
  duration_ms?: number
  error?: string
  error_class?: string
  rule?: string
  findings?: { rule: string; category?: string; count: number }[]
}

export interface LogOtherData {
  admin_info?: {
    request_policy?: PolicyEvent[]
    request_plugins?: RequestPluginAdminStep[]
    is_multi_key?: boolean
    multi_key_index?: number
    use_channel?: number[]
    local_count_tokens?: boolean
    usage_billing_path?: UsageBillingPath | string
    channel_affinity?: ChannelAffinityInfo
    // Top-up audit fields (type=1, admin only)
    payment_method?: string
    callback_payment_method?: string
    caller_ip?: string
    server_ip?: string
    version?: string
    node_name?: string
    // Operator identity for audit logs (type=3, admin only)
    admin_username?: string
    admin_id?: number | string
    admin_role?: number
    auth_method?: 'session' | 'access_token' | string
    // Quota saturation marker: set when a quota conversion clamped at the
    // supported single-request bound (overflow/underflow) or hit a NaN fallback while computing
    // this request's charge. Admin-only (nested under admin_info).
    quota_saturation?: {
      op: string
      kind: 'overflow' | 'underflow' | 'nan'
      original: number
      clamped: number
    }
    // Reject / intercept reason (admin only)
    reject_reason?: string
    task_plugin?: TaskPluginInfo
  }
  root_info?: {
    task_plugin?: TaskPluginRuntimeInfo
    upstream_task_id?: string
    node_name?: string
  }
  // Structured log content: English source keys plus params, rendered in the
  // viewer's language. `content` keeps the English text for older clients.
  content_parts?: {
    key: string
    params?: Record<string, string | number | boolean>
  }[]
  // Language-independent operation descriptor (audit/login logs).
  // Frontend renders localized content from action + params via i18n templates.
  op?: {
    action?: string
    params?: Record<string, string | number | boolean | string[]>
  }
  // Operation audit details written by the admin-audit fallback in authHelper (type=3, admin only)
  audit_info?: {
    method?: string
    route?: string
    path?: string
    status?: number
    success?: boolean
    params?: Record<string, string>
  }
  // Login audit fields (type=7); visible to the log owner
  login_method?: string
  user_agent?: string
  request_path?: string
  request_conversion?: string[]
  ws?: boolean
  audio?: boolean
  audio_input?: number
  audio_output?: number
  text_input?: number
  text_output?: number
  cache_tokens?: number
  image_cache_tokens?: number
  billing_tokens?: Record<string, number>
  cache_creation_tokens?: number
  cache_creation_tokens_5m?: number
  cache_creation_tokens_1h?: number
  cache_creation_tokens_12h?: number
  claude?: boolean
  model_ratio?: number
  completion_ratio?: number
  model_price?: number
  group_ratio?: number
  user_group_ratio?: number
  cache_ratio?: number
  cache_creation_ratio?: number
  cache_creation_ratio_5m?: number
  cache_creation_ratio_1h?: number
  cache_creation_ratio_12h?: number
  is_model_mapped?: boolean
  upstream_model_name?: string
  // Diagnostic only. Whether the names disagree is derived in the UI via
  // isResponseModelMismatch so old rows follow the current comparison rule.
  response_model?: {
    requested_model: string
    upstream_model: string
    returned_model: string
  }
  audio_ratio?: number
  audio_completion_ratio?: number
  frt?: number
  // Tiered (expression-based) billing fields, set by backend when
  // billing_mode === 'tiered_expr'. expr_b64 is the base64-encoded billing
  // expression; the matched tier and request-rule traces come from the actual
  // settlement run.
  billing_mode?: string
  billing_unit?: 'token' | 'request'
  fixed_price?: number
  image_count?: number
  expr_b64?: string
  matched_tier?: string
  request_rules?: RequestRuleTrace[]
  usage_facts?: Record<string, string | number>
  image_billing?: {
    input_count: number
    output_count: number
    large_output_count: number
    output_sizes?: string[]
  }
  reasoning_effort?: string
  image?: boolean
  image_ratio?: number
  image_output?: number
  web_search?: boolean
  web_search_call_count?: number
  web_search_price?: number
  file_search?: boolean
  file_search_call_count?: number
  file_search_price?: number
  tool_surcharges?: ToolSurchargeItem[]
  audio_input_seperate_price?: boolean
  audio_input_token_count?: number
  audio_input_price?: number
  image_generation_call?: boolean
  image_generation_call_price?: number
  image_generation_call_count?: number
  is_system_prompt_overwritten?: boolean
  po?: string[]
  request_plugins?: RequestPluginRecordItem[]
  billing_source?: string
  group?: string
  stream_status?: {
    status?: string
    end_reason?: string
    error_count?: number
    end_error?: string
    errors?: string[]
  }
  // Violation fee fields
  violation_fee?: boolean
  violation_fee_code?: string
  violation_fee_marker?: string
  fee_quota?: number
  // Task-related fields (for refund logs, type=6)
  is_task?: boolean
  // The submitting request returned the task result itself (an immediate
  // result, or an OpenAI Images request the gateway waited on).
  task_sync?: boolean
  // The inline result was not persisted, so no artifact can be retrieved.
  result_discarded?: boolean
  task_id?: string
  reason?: string
  pre_consumed_quota?: number
  actual_quota?: number
  // Subscription billing fields
  subscription_plan_id?: string
  subscription_plan_title?: string
  subscription_id?: string
  subscription_pre_consumed?: number
  subscription_post_delta?: number
  subscription_consumed?: number
  subscription_remain?: number
  subscription_total?: number
}

/**
 * Log statistics data
 */
export interface LogStatistics {
  quota: number
  rpm: number
  tpm: number
}

// ============================================================================
// Drawing Logs (MjProxy) Types
// ============================================================================

export interface MidjourneyLog {
  id: number
  user_id: number
  username?: string
  channel_id: number
  code: number
  mj_id: string
  action: string // IMAGINE, UPSCALE, VARIATION, etc. (backend field name)
  submit_time: number // milliseconds
  finish_time?: number // milliseconds
  start_time?: number // milliseconds
  fail_reason?: string
  progress: string
  prompt: string
  prompt_en?: string
  description?: string
  buttons?: string
  properties?: string
  image_url?: string
  status: string // NOT_START, SUBMITTED, IN_PROGRESS, SUCCESS, FAILURE, MODAL
  other?: string
  created_at?: number
  updated_at?: number
}

// ============================================================================
// Task Logs Types
// ============================================================================

export interface TaskLog {
  id: number
  user_id: number
  group?: string
  username?: string
  platform: string // Public task platform such as seedance, suno, or kling.
  model?: string // 客户端请求的模型，不公开映射后的上游模型。
  task_id: string
  request_id?: string
  upstream_task_id?: string
  action: string // MUSIC, LYRICS, GENERATE, TEXT_GENERATE, etc.
  channel_id: number
  channel_name?: string
  quota: number // 当前任务净费用；终态结算前表示预扣费。
  submit_time: number // seconds
  start_time?: number // seconds
  finish_time?: number // seconds
  duration?: number // Requested output duration in seconds; -1 means automatic.
  progress?: string
  progress_message_en?: string
  data?: unknown
  properties?: {
    input?: string
    upstream_model_name?: string
    origin_model_name?: string
  }
  legacy_video_available?: boolean
  // A synchronous result returned inline and never persisted; artifact
  // retrieval is not offered for it.
  result_discarded?: boolean
  fail_reason?: string
  result_url?: string
  status: string // NOT_START, SUBMITTED, IN_PROGRESS, SUCCESS, FAILURE, QUEUED, UNKNOWN
  admin_info?: {
    request_id?: string
    request_path?: string
    task_plugin?: TaskPluginInfo
  }
  root_info?: {
    task_plugin?: TaskPluginRuntimeInfo
    upstream_task_id?: string
    node_name?: string
  }
  created_at?: number
  updated_at?: number
}

export interface TaskPluginInfo {
  key: string
  name: string
  version?: string
  author?: TaskPluginAuthor
}

export interface TaskPluginAuthor {
  name: string
  url?: string
}

export interface TaskPluginRuntimeInfo {
  key: string
  version: string
  api_version: number
  generation: number
}

export type TaskArtifactType = 'image' | 'video' | 'audio' | 'file'

export interface TaskArtifact {
  key: string
  type: TaskArtifactType
  mime_type?: string
  content_url: string
}

export interface AudioClip {
  clip_id?: string
  id?: string
  title?: string
  tags?: string
  duration?: number
  audio_url?: string
  image_url?: string
  image_large_url?: string
  metadata?: {
    tags?: string
    duration?: number
  }
}

export interface TaskArtifactProjection {
  artifacts: TaskArtifact[]
  legacyContentUrl?: string
  legacyAudioClips?: AudioClip[]
}

export interface TaskArtifactsResponse {
  success: boolean
  message?: string
  code?: string
  data?: {
    artifacts?: unknown
    legacy_content_url?: unknown
    legacy_audio_clips?: unknown
  }
}

export interface SeedanceTaskLog {
  id: number
  type?: 'seedance' | 'wan' | 'minimax' | string
  user_id: number
  username?: string
  group: string
  token_id: number
  token_name: string
  submit_time: number
  finish_time?: number
  task_id: string
  request_id?: string
  status: string
  model: string
  resolution?: string
  duration?: number
  input_has_video?: boolean
  model_price?: number
  expr_b64?: string
  matched_tier?: string
  group_ratio: number
  pre_consumed_quota: number
  actual_quota?: number
  quota_delta?: number
  total_tokens: number
  completion_tokens: number
  usage_total_seconds?: number
  usage_input_seconds?: number
  usage_output_seconds?: number
  usage_input_images?: number
  usage_input_audio_seconds?: number
  fail_reason?: string
  result_url?: string
  channel_id?: number
  channel_name?: string
  upstream_task_id?: string
}

export interface SeedanceTaskSummary {
  total_count: number
  success_count: number
  failure_count: number
  total_quota: number
  total_tokens: number
  total_pre_consume: number
}

export interface GetSeedanceTaskLogsResponse {
  success: boolean
  message?: string
  data?: {
    items: SeedanceTaskLog[]
    total: number
    page: number
    page_size: number
    summary: SeedanceTaskSummary
  }
}

export interface GetSeedanceTaskLogsParams {
  p?: number
  page_size?: number
  model_name?: string
  group?: string
  token_name?: string
  username?: string
  task_id?: string
  request_id?: string
  upstream_task_id?: string
  status?: TaskLogStatusFilter
  start_timestamp?: number
  end_timestamp?: number
  channel_id?: string
  type?: 'seedance' | 'wan' | 'minimax'
}

// ============================================================================
// Material Library Log Types
// ============================================================================

export type MaterialLogOutcome = 'success' | 'failure'

export interface MaterialLog {
  request_id: string
  /** 日志详情的唯一标识；旧版本接口未提供时回退到 request_id。 */
  log_id?: string
  created_at: number
  user_id: number
  username?: string
  token_id: number
  token_name?: string
  group_name?: string
  channel_id: number
  channel_name?: string
  action: string
  method: string
  path: string
  public_asset_id?: string
  status_code: number
  outcome: MaterialLogOutcome
  error_code?: string
  error_message?: string
  duration_ms: number
  provider?: string
}

export interface MaterialLogDetail extends MaterialLog {
  source_url?: string
}

// ============================================================================
// Common Log Types
// ============================================================================

export interface GetLogsParams {
  p?: number
  page_size?: number
  type?: number
  user_id?: number
  username?: string
  token_name?: string
  model_name?: string
  start_timestamp?: number
  end_timestamp?: number
  channel?: number
  group?: string
  request_id?: string
  upstream_request_id?: string
  cursor_mode?: number
  cursor?: string
}

export interface GetLogsResponse {
  success: boolean
  message?: string
  data?: {
    items:
      | UsageLog[]
      | MidjourneyLog[]
      | TaskLog[]
      | MaterialLog[]
      | SeedanceTaskLog[]
    total?: number
    page?: number
    page_size: number
    summary?: SeedanceTaskSummary
    has_more?: boolean
    next_cursor?: string
  }
}

export interface GetLogStatsParams {
  type?: number
  user_id?: number
  username?: string
  token_name?: string
  model_name?: string
  start_timestamp?: number
  end_timestamp?: number
  channel?: number
  group?: string
  request_id?: string
  upstream_request_id?: string
}

export interface GetLogStatsResponse {
  success: boolean
  message?: string
  data?: LogStatistics
}

// ============================================================================
// Drawing Log Types
// ============================================================================

export interface GetMidjourneyLogsParams {
  p?: number
  page_size?: number
  username?: string
  channel_id?: string
  mj_id?: string
  start_timestamp?: number
  end_timestamp?: number
}

// ============================================================================
// Task Log Types
// ============================================================================

export interface GetTaskLogsParams {
  p?: number
  page_size?: number
  channel_id?: string
  task_id?: string
  request_id?: string
  username?: string
  status?: TaskLogStatusFilter
  start_timestamp?: number
  end_timestamp?: number
}

export interface GetMaterialLogsParams {
  p?: number
  page_size?: number
  start_timestamp?: number
  end_timestamp?: number
  request_id?: string
  public_asset_id?: string
  channel_id?: string
  username?: string
  outcome?: MaterialLogOutcome
}

export interface MaterialLogQPMStats {
  peak_24h: number
  current: number
}

export interface GetMaterialLogQPMStatsResponse {
  success: boolean
  message?: string
  data?: MaterialLogQPMStats
}

export interface GetMaterialLogDetailResponse {
  success: boolean
  message?: string
  data?: MaterialLogDetail
}

export type UsageStatsReportType = 'summary' | 'user' | 'channel'
export type UsageStatsDataScope = 'all' | 'managed' | 'self'
export type UsageStatsGroupBy =
  | 'detail'
  | 'date'
  | 'user'
  | 'channel'
  | 'channel_user'
export type UsageStatsSortBy =
  | 'date'
  | 'net_quota'
  | 'request_count'
  | 'total_tokens'
  | 'cache_tokens'
export type UsageStatsSortOrder = 'asc' | 'desc'

export interface UsageStatsParams {
  date_preset?: string
  start_date?: string
  end_date?: string
  p?: number
  page_size?: number
  channel_id?: number
  username?: string
  user_remark?: string
  token_name?: string
  model_name?: string
  group_name?: string
  billing_source?: string
  group_by?: UsageStatsGroupBy
  sort_by?: UsageStatsSortBy
  sort_order?: UsageStatsSortOrder
}

export interface IntradayUsageStatsParams {
  p?: number
  page_size?: number
  channel_id?: number
  username?: string
  user_remark?: string
  token_name?: string
  model_name?: string
  group_by: 'user'
  sort_by?: UsageStatsSortBy
  sort_order?: UsageStatsSortOrder
}

export interface UsageStatsBaseRow {
  stat_date: string
  request_count: number
  stream_count: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
  cache_read_tokens: number
  cache_write_tokens: number
  cache_write_5m_tokens: number
  cache_write_1h_tokens: number
  audio_input_tokens: number
  audio_output_tokens: number
  image_input_tokens: number
  image_output_tokens: number
  gross_quota: number
  refund_quota: number
  net_quota: number
  use_time_sum: number
  first_response_time_sum: number
}

export type UsageStatsTotals = Omit<UsageStatsBaseRow, 'stat_date'>

export interface UsageChannelStatsRow extends UsageStatsBaseRow {
  channel_id: number
  channel_name: string
  user_id?: number
  username?: string
  model_name: string
  upstream_model_name: string
}

export interface UsageUserStatsRow extends UsageStatsBaseRow {
  user_id: number
  username: string
  user_remark?: string
  token_id: number
  token_name: string
  model_name: string
  upstream_model_name: string
  billing_source: string
}

export interface UsageSummaryStatsRow extends UsageStatsBaseRow {
  active_user_count?: number
  active_channel_count?: number
  active_model_count: number
}

export type UsageStatsRow =
  | UsageChannelStatsRow
  | UsageUserStatsRow
  | UsageSummaryStatsRow

export interface GetUsageStatsResponse<T = UsageStatsRow> {
  success: boolean
  message?: string
  data?: {
    items: T[]
    total?: number
    page?: number
    page_size?: number
    latest_date: string
    start_date: string
    end_date: string
    quota_per_unit: number
    totals?: UsageStatsTotals
  }
}

export interface GetIntradayUsageStatsResponse {
  success: boolean
  message?: string
  data?: {
    items: UsageUserStatsRow[]
    totals?: UsageStatsTotals
    total?: number
    page?: number
    page_size?: number
    stat_date: string
    as_of: string | number
    provisional: boolean
    quota_per_unit: number
  }
}

// ============================================================================
// Fetch Logs Configuration
// ============================================================================

/**
 * Configuration for fetching logs by category
 */
export interface FetchLogsConfig {
  logCategory: LogCategory
  dataScope: LogsDataScope
  page: number
  pageSize: number
  searchParams: Record<string, unknown>
  columnFilters: Array<{ id: string; value: unknown }>
  cursor?: string
  cursorMode?: boolean
}

// ============================================================================
// User Info Types
// ============================================================================

export interface UserInfo {
  id: number
  username: string
  display_name?: string
  quota: number
  used_quota: number
  request_count: number
  group?: string
  aff_code?: string
  aff_count?: number
  aff_quota?: number
  remark?: string
}
