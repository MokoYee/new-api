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
import { z } from 'zod'

import {
  CLAUDE_FIELD_PASSTHROUGH_TYPES,
  CHANNEL_TYPE_NEW_API,
  CHANNEL_TYPE_OLLAMA,
  CHANNEL_TYPE_SGLANG,
  CHANNEL_TYPE_TASK_PLUGIN,
  CHANNEL_TYPE_VLLM,
  CHANNEL_STATUS,
  ERROR_MESSAGES,
  FIELD_PASSTHROUGH_TYPES,
  MODEL_FETCHABLE_TYPES,
  OPENAI_FIELD_PASSTHROUGH_TYPES,
} from '../constants'
import type { Channel, ChannelUpdatePayload } from '../types'
import {
  CHANNEL_TYPE_ADVANCED_CUSTOM,
  advancedCustomConfigUsesRelativeUpstreamPath,
  hasValidAdvancedCustomModelListRoute,
  parseAdvancedCustomConfig,
  stringifyAdvancedCustomConfig,
  validateAdvancedCustomConfig,
} from './advanced-custom'
import { readTaskExtendPluginKeys } from './channel-plugin-extensions'
import { supportsResponsesWebSocket } from './responses-websocket'

// ============================================================================
// Form Validation Schema
// ============================================================================

const SUPPORTED_PROXY_PROTOCOLS = new Set([
  'http:',
  'https:',
  'socks5:',
  'socks5h:',
])

function isOptionalProxyURL(value: string | undefined): boolean {
  const trimmedValue = value?.trim() || ''
  if (!trimmedValue) return true

  const schemeSeparatorIndex = trimmedValue.indexOf('://')
  if (schemeSeparatorIndex <= 0) return false

  const authorityAndSuffix = trimmedValue.slice(schemeSeparatorIndex + 3)
  const suffixIndex = authorityAndSuffix.search(/[/?#]/)
  if (suffixIndex >= 0 && authorityAndSuffix.slice(suffixIndex) !== '/') {
    return false
  }

  try {
    const parsedURL = new URL(trimmedValue)
    return (
      SUPPORTED_PROXY_PROTOCOLS.has(parsedURL.protocol) &&
      Boolean(parsedURL.hostname) &&
      parsedURL.port !== '0'
    )
  } catch {
    return false
  }
}

export const HTTP_PROTOCOL_AUTO = 'auto'
export const HTTP_PROTOCOL_HTTP1 = 'http1'
export const MAX_HTTP2_CONNECTION_SHARDS = 8

export function normalizeHttpProtocol(
  value: string | undefined | null
): 'auto' | 'http1' {
  const normalized = String(value || '')
    .trim()
    .toLowerCase()
  if (normalized === HTTP_PROTOCOL_HTTP1) {
    return HTTP_PROTOCOL_HTTP1
  }
  return HTTP_PROTOCOL_AUTO
}

export function normalizeHttp2ConnectionShards(
  value: number | undefined | null
): number {
  if (value == null || Number.isNaN(value) || value === 0) {
    return 1
  }
  if (value < 1) {
    return 1
  }
  if (value > MAX_HTTP2_CONNECTION_SHARDS) {
    return MAX_HTTP2_CONNECTION_SHARDS
  }
  return value
}

function parseOptionalJson(value: string | undefined): unknown {
  if (!value?.trim()) return undefined
  return JSON.parse(value)
}

function isJsonObjectValue(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function isOptionalJsonObject(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    return parsed === undefined || isJsonObjectValue(parsed)
  } catch {
    return false
  }
}

function isOptionalModelMapping(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    if (parsed === undefined) return true
    if (!isJsonObjectValue(parsed)) return false
    return Object.values(parsed).every((item) => typeof item === 'string')
  } catch {
    return false
  }
}

function isOptionalStatusCodeMapping(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    if (parsed === undefined) return true
    if (!isJsonObjectValue(parsed)) return false
    return Object.entries(parsed).every(([from, to]) => {
      const fromCode = Number(from)
      const toCode = parseStatusCodeMappingTarget(to)
      if (
        Number.isInteger(fromCode) &&
        fromCode >= 100 &&
        fromCode <= 599 &&
        toCode !== null &&
        isJsonObjectValue(to)
      ) {
        if (
          'passthrough_body' in to &&
          typeof to.passthrough_body !== 'boolean'
        ) {
          return false
        }
        if (
          'custom_message' in to &&
          (typeof to.custom_message !== 'string' ||
            to.custom_message.trim().length > 512)
        ) {
          return false
        }
        if (to.passthrough_body === false) {
          return (
            typeof to.custom_message === 'string' &&
            to.custom_message.trim().length > 0
          )
        }
        return !('custom_message' in to)
      }
      return false
    })
  } catch {
    return false
  }
}

function parseStatusCodeMappingTarget(value: unknown): number | null {
  if (typeof value === 'number' && Number.isInteger(value)) {
    return value >= 100 && value <= 599 ? value : null
  }
  if (typeof value === 'string') {
    const code = Number(value.trim())
    return Number.isInteger(code) && code >= 100 && code <= 599 ? code : null
  }
  if (!isJsonObjectValue(value)) return null

  for (const candidate of [
    value.code,
    value.to,
    value.mapped_code,
    value.status_code,
  ]) {
    const code = parseStatusCodeMappingTarget(candidate)
    if (code !== null) return code
  }
  return null
}

function splitStatusCodeMappingKeywords(value: string): string[] {
  return value
    .split(/\r?\n/)
    .map((keyword) => keyword.trim())
    .filter(Boolean)
}

function parseStatusCodeMappingKeywords(value: unknown): string[] {
  if (!isJsonObjectValue(value)) return []

  const rawKeywords = value.keywords ?? value.keyword
  if (typeof rawKeywords === 'string') {
    return splitStatusCodeMappingKeywords(rawKeywords)
  }
  if (Array.isArray(rawKeywords)) {
    return rawKeywords.flatMap((item) =>
      typeof item === 'string' ? splitStatusCodeMappingKeywords(item) : []
    )
  }
  return []
}

function normalizeStatusCodeMapping(value: string | undefined): string {
  if (!value?.trim()) return ''

  try {
    const parsed = JSON.parse(value)
    if (!isJsonObjectValue(parsed)) return value

    const normalized: Record<
      string,
      {
        code: string
        keywords?: string[]
        passthrough_body?: boolean
        custom_message?: string
      }
    > = {}
    for (const [from, mapping] of Object.entries(parsed)) {
      const fromCode = Number(from.trim())
      const toCode = parseStatusCodeMappingTarget(mapping)
      if (
        !Number.isInteger(fromCode) ||
        fromCode < 100 ||
        fromCode > 599 ||
        toCode === null ||
        !isJsonObjectValue(mapping)
      ) {
        return value
      }
      const keywords = parseStatusCodeMappingKeywords(mapping)
      const passthroughBody = isJsonObjectValue(mapping)
        ? mapping.passthrough_body
        : undefined
      const customMessage = isJsonObjectValue(mapping)
        ? mapping.custom_message
        : undefined
      if (
        passthroughBody !== undefined &&
        typeof passthroughBody !== 'boolean'
      ) {
        return value
      }
      if (
        customMessage !== undefined &&
        (typeof customMessage !== 'string' || customMessage.trim().length > 512)
      ) {
        return value
      }
      if (
        passthroughBody === false &&
        (typeof customMessage !== 'string' || !customMessage.trim())
      ) {
        return value
      }
      if (customMessage !== undefined && passthroughBody !== false) {
        return value
      }
      normalized[String(fromCode)] = {
        code: String(toCode),
        ...(keywords.length > 0 ? { keywords } : {}),
        ...(passthroughBody !== undefined
          ? { passthrough_body: passthroughBody }
          : {}),
        ...(passthroughBody === false && typeof customMessage === 'string'
          ? { custom_message: customMessage.trim() }
          : {}),
      }
    }
    return JSON.stringify(normalized, null, 2)
  } catch {
    return value
  }
}

function isOptionalHTTPSOrigin(value: string | undefined): boolean {
  const trimmed = String(value || '').trim()
  if (trimmed === '') return true
  try {
    const parsed = new URL(trimmed)
    return (
      parsed.protocol === 'https:' &&
      parsed.hostname !== '' &&
      parsed.username === '' &&
      parsed.password === '' &&
      (parsed.pathname === '' || parsed.pathname === '/') &&
      parsed.search === '' &&
      parsed.hash === ''
    )
  } catch {
    return false
  }
}

function isOptionalHTTPSBaseURL(value: string | undefined): boolean {
  const trimmed = String(value || '').trim()
  if (trimmed === '') return true
  try {
    const parsed = new URL(trimmed)
    return (
      parsed.protocol === 'https:' &&
      parsed.hostname !== '' &&
      parsed.username === '' &&
      parsed.password === '' &&
      parsed.search === '' &&
      parsed.hash === ''
    )
  } catch {
    return false
  }
}

function isCodexCredential(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    if (parsed === undefined) return true
    return (
      isJsonObjectValue(parsed) &&
      typeof parsed.access_token === 'string' &&
      parsed.access_token.trim().length > 0 &&
      typeof parsed.account_id === 'string' &&
      parsed.account_id.trim().length > 0
    )
  } catch {
    return false
  }
}

function isVertexJsonKey(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    if (parsed === undefined) return true
    if (Array.isArray(parsed)) {
      return parsed.every((item) => isJsonObjectValue(item))
    }
    return isJsonObjectValue(parsed)
  } catch {
    return false
  }
}

function addRequiredIssue(
  ctx: z.RefinementCtx,
  path: string,
  message: string
): void {
  ctx.addIssue({
    code: z.ZodIssueCode.custom,
    path: [path],
    message,
  })
}

export const channelFormSchema = z
  .object({
    name: z.string().min(1, ERROR_MESSAGES.REQUIRED_NAME),
    type: z.number().min(0, ERROR_MESSAGES.REQUIRED_TYPE),
    base_url: z.string().optional(),
    task_plugin_key: z.string().optional(),
    task_extend_plugin_keys: z.array(z.string()).optional(),
    request_plugins: z.array(z.string()).optional(),
    aihub_channel: z.enum(['h3-global', 'h3-cn', 'h3-vod']).optional(),
    key: z.string(),
    api_secret: z.string().optional(),
    material_access_key: z.string().optional(),
    material_secret_key: z.string().optional(),
    openai_organization: z.string().optional(),
    models: z.string().min(1, ERROR_MESSAGES.REQUIRED_MODELS),
    group: z.array(z.string()).min(1, ERROR_MESSAGES.REQUIRED_GROUP),
    model_mapping: z
      .string()
      .optional()
      .refine(
        isOptionalModelMapping,
        'Model mapping must be a JSON object with string values'
      ),
    priority: z.number().optional(),
    weight: z.number().optional(),
    test_model: z.string().optional(),
    auto_ban: z.number().optional(),
    status: z.number(),
    status_code_mapping: z
      .string()
      .optional()
      .refine(
        isOptionalStatusCodeMapping,
        'Status code mapping must use valid HTTP status codes'
      ),
    tag: z.string().optional(),
    remark: z
      .string()
      .max(255, 'Remark must be less than 255 characters')
      .optional(),
    setting: z
      .string()
      .optional()
      .refine(isOptionalJsonObject, ERROR_MESSAGES.INVALID_JSON),
    param_override: z
      .string()
      .optional()
      .refine(isOptionalJsonObject, ERROR_MESSAGES.INVALID_JSON),
    header_override: z
      .string()
      .optional()
      .refine(isOptionalJsonObject, ERROR_MESSAGES.INVALID_JSON),
    settings: z
      .string()
      .optional()
      .refine(isOptionalJsonObject, ERROR_MESSAGES.INVALID_JSON),
    advanced_custom: z.string().optional(),
    other: z.string().optional(),
    // Multi-key options (not sent to backend directly)
    multi_key_mode: z.enum(['single', 'batch', 'multi_to_single']).optional(),
    multi_key_type: z.enum(['random', 'polling']).optional(),
    batch_add_set_key_prefix_2_name: z.boolean().optional(),
    key_mode: z.enum(['append', 'replace']).optional(), // For editing multi-key channels
    // Channel extra settings (stored in setting JSON, not sent directly)
    force_format: z.boolean().optional(),
    thinking_to_content: z.boolean().optional(),
    proxy: z
      .string()
      .optional()
      .refine(isOptionalProxyURL, ERROR_MESSAGES.INVALID_PROXY),
    upstream_request_id_header: z
      .string()
      .trim()
      .max(64, 'Upstream request ID header must be at most 64 characters')
      .regex(/^[!#$%&'*+\-.^_`|~0-9A-Za-z]*$/, 'Invalid HTTP header name')
      .optional(),
    http_protocol: z.enum(['auto', 'http1']).optional(),
    http2_connection_shards: z.number().int().optional(),
    tls_insecure_skip_verify: z.boolean().optional(),
    pass_through_body_enabled: z.boolean().optional(),
    responses_websocket_enabled: z.boolean().optional(),
    system_prompt: z.string().optional(),
    system_prompt_override: z.boolean().optional(),
    asset_base_url: z.string().optional(),
    asset_region: z.string().optional(),
    asset_project_name: z.string().optional(),
    asset_pool_id: z.string().optional(),
    video_cdn_base_url: z.string().optional(),
    // Type-specific settings (stored in settings JSON)
    is_enterprise_account: z.boolean().optional(), // OpenRouter specific
    vertex_key_type: z.enum(['json', 'api_key']).optional(), // Vertex AI specific
    vertex_project_id: z.string().optional(), // Vertex AI specific (api_key mode only)
    vertex_api_version: z.enum(['v1', 'v1beta1']).optional(), // Vertex AI Google model (Gemini, Imagen) path version
    aws_key_type: z.enum(['ak_sk', 'api_key']).optional(), // AWS specific
    aws_api_type: z.enum(['invoke_model', 'mantle']).optional(),
    azure_responses_version: z.string().optional(), // Azure specific
    // Field passthrough controls (stored in settings JSON)
    allow_service_tier: z.boolean().optional(), // OpenAI/Anthropic
    disable_store: z.boolean().optional(), // OpenAI only
    allow_safety_identifier: z.boolean().optional(), // OpenAI only
    allow_include_obfuscation: z.boolean().optional(), // OpenAI: include usage obfuscation
    allow_inference_geo: z.boolean().optional(), // OpenAI/Anthropic: inference geography
    allow_speed: z.boolean().optional(), // Anthropic: speed mode control
    claude_beta_query: z.boolean().optional(), // Anthropic: beta query passthrough
    ollama_openai_chat: z.boolean().optional(), // Ollama: OpenAI-compatible /v1/chat/completions instead of native /api/chat
    disable_task_polling_sleep: z.boolean().optional(),
    disable_data_inspection: z.boolean().optional(),
    // Upstream model update settings (stored in settings JSON)
    upstream_model_update_check_enabled: z.boolean().optional(),
    upstream_model_update_auto_sync_enabled: z.boolean().optional(),
    upstream_model_update_ignored_models: z.string().optional(),
    // The bound plugin's channel settings (type 61, stored in settings JSON)
    plugin_config: z.record(z.string(), z.unknown()).optional(),
    // Their values as typed, null until edited (not sent to backend)
    plugin_config_draft: z
      .record(z.string(), z.unknown())
      .nullable()
      .optional(),
  })
  .superRefine((data, ctx) => {
    if (
      [
        3,
        8,
        36,
        45,
        CHANNEL_TYPE_NEW_API,
        CHANNEL_TYPE_TASK_PLUGIN,
        1003,
        10020,
        10021,
        10022,
        10023,
        10024,
        10025,
        10026,
        10027,
        10028,
        10029,
        10030,
        CHANNEL_TYPE_VLLM,
        CHANNEL_TYPE_SGLANG,
      ].includes(data.type) &&
      !normalizeBaseUrl(data.base_url)
    ) {
      addRequiredIssue(
        ctx,
        'base_url',
        'Base URL is required for this channel type'
      )
    }
    if (
      data.type === CHANNEL_TYPE_TASK_PLUGIN &&
      !data.task_plugin_key?.trim()
    ) {
      addRequiredIssue(ctx, 'task_plugin_key', 'Task plugin is required')
    }

    if (data.type === 10020 && !normalizeBaseUrl(data.asset_base_url)) {
      addRequiredIssue(
        ctx,
        'asset_base_url',
        'Material Base URL is required for TurboVideo'
      )
    }

    if (data.type === 10021) {
      const hasKey = Boolean(data.key?.trim())
      const hasSecret = Boolean(data.api_secret?.trim())
      if (hasKey !== hasSecret) {
        addRequiredIssue(
          ctx,
          hasKey ? 'api_secret' : 'key',
          'API Key and API Secret must be provided together'
        )
      }
      if (data.multi_key_mode && data.multi_key_mode !== 'single') {
        addRequiredIssue(
          ctx,
          'multi_key_mode',
          'VVDance channels only support single credential mode'
        )
      }
      if (
        /[|\r\n]/.test(data.key || '') ||
        /[|\r\n]/.test(data.api_secret || '')
      ) {
        addRequiredIssue(
          ctx,
          'key',
          'API Key and API Secret cannot contain separators or line breaks'
        )
      }
      const assetRegion = data.asset_region?.trim() || ''
      if (assetRegion && !/^[a-z0-9][a-z0-9-]{0,62}$/.test(assetRegion)) {
        addRequiredIssue(
          ctx,
          'asset_region',
          'Material Region must contain 1 to 63 lowercase letters, numbers, or hyphens'
        )
      }
    }

    if (data.type === 10023) {
      if (data.multi_key_mode && data.multi_key_mode !== 'single') {
        addRequiredIssue(
          ctx,
          'multi_key_mode',
          'Ark Seedance channels only support single credential mode'
        )
      }
      if (
        /[|\r\n]/.test(data.key || '') ||
        /[|\r\n]/.test(data.material_access_key || '') ||
        /[|\r\n]/.test(data.material_secret_key || '')
      ) {
        addRequiredIssue(
          ctx,
          'key',
          'Ark credentials cannot contain separators or line breaks'
        )
      }
      if (!isOptionalHTTPSBaseURL(data.base_url)) {
        addRequiredIssue(
          ctx,
          'base_url',
          'Video API Base URL must be a valid HTTPS URL'
        )
      }
      if (!normalizeBaseUrl(data.asset_base_url)) {
        addRequiredIssue(
          ctx,
          'asset_base_url',
          'Material Base URL is required for Ark Seedance'
        )
      } else if (!isOptionalHTTPSOrigin(data.asset_base_url)) {
        addRequiredIssue(
          ctx,
          'asset_base_url',
          'Material Base URL must be an HTTPS origin without a path'
        )
      }
      const assetRegion = data.asset_region?.trim() || ''
      if (assetRegion && !/^[a-z0-9][a-z0-9-]{0,62}$/.test(assetRegion)) {
        addRequiredIssue(
          ctx,
          'asset_region',
          'Material Region must contain 1 to 63 lowercase letters, numbers, or hyphens'
        )
      }
      const projectName = data.asset_project_name?.trim() || ''
      if (
        !projectName ||
        [...projectName].length > 255 ||
        /[\r\n]/.test(projectName)
      ) {
        addRequiredIssue(
          ctx,
          'asset_project_name',
          'Material ProjectName must contain 1 to 255 characters without line breaks'
        )
      }
    }

    if (data.type === 10022) {
      if (data.multi_key_mode && data.multi_key_mode !== 'single') {
        addRequiredIssue(
          ctx,
          'multi_key_mode',
          'ECloudDance channels only support single credential mode'
        )
      }
      if (
        /[|\r\n]/.test(data.key || '') ||
        /[|\r\n]/.test(data.material_access_key || '') ||
        /[|\r\n]/.test(data.material_secret_key || '')
      ) {
        addRequiredIssue(
          ctx,
          'key',
          'ECloudDance credentials cannot contain separators or line breaks'
        )
      }
      if (!isOptionalHTTPSBaseURL(data.base_url)) {
        addRequiredIssue(
          ctx,
          'base_url',
          'Video API Base URL must be a valid HTTPS URL'
        )
      }
      if (!normalizeBaseUrl(data.asset_base_url)) {
        addRequiredIssue(
          ctx,
          'asset_base_url',
          'Material Base URL is required for ECloudDance'
        )
      } else if (!isOptionalHTTPSOrigin(data.asset_base_url)) {
        addRequiredIssue(
          ctx,
          'asset_base_url',
          'Material Base URL must be an HTTPS origin without a path'
        )
      }
      if (!/^[A-Za-z0-9._-]{1,128}$/.test(data.asset_pool_id?.trim() || '')) {
        addRequiredIssue(
          ctx,
          'asset_pool_id',
          'Material Pool ID must contain 1 to 128 letters, numbers, dots, underscores, or hyphens'
        )
      }
    }

    if (
      data.type === 10025 ||
      data.type === 10026 ||
      data.type === 10027 ||
      data.type === 10028 ||
      data.type === 10029 ||
      data.type === 10030
    ) {
      if (data.multi_key_mode && data.multi_key_mode !== 'single') {
        addRequiredIssue(
          ctx,
          'multi_key_mode',
          data.type === 10026
            ? 'AI-Ping channels only support single credential mode'
            : 'Seedance Bearer channels only support single credential mode'
        )
      }
      if (/[|\r\n]/.test(data.key || '')) {
        addRequiredIssue(
          ctx,
          'key',
          'API key cannot contain separators or line breaks'
        )
      }
      const assetRegion = data.asset_region?.trim() || ''
      if (
        data.type !== 10029 &&
        data.type !== 10030 &&
        assetRegion &&
        !/^[a-z0-9][a-z0-9-]{0,62}$/.test(assetRegion)
      ) {
        addRequiredIssue(
          ctx,
          'asset_region',
          'Material Region must contain 1 to 63 lowercase letters, numbers, or hyphens'
        )
      }
      if (!isOptionalHTTPSBaseURL(data.base_url)) {
        addRequiredIssue(
          ctx,
          'base_url',
          'Video API Base URL must be a valid HTTPS URL'
        )
      }
      if (
        [10025, 10027, 10028].includes(data.type) &&
        !isOptionalHTTPSBaseURL(data.asset_base_url)
      ) {
        addRequiredIssue(
          ctx,
          'asset_base_url',
          'Material Base URL must be a valid HTTPS URL'
        )
      }
      const projectName = data.asset_project_name?.trim() || ''
      if (
        [10025, 10027, 10028].includes(data.type) &&
        projectName &&
        ([...projectName].length > 255 || /[\r\n]/.test(projectName))
      ) {
        addRequiredIssue(
          ctx,
          'asset_project_name',
          'Material ProjectName must contain 1 to 255 characters without line breaks'
        )
      }
    }

    if (
      (data.type === 10020 || data.type === 10023) &&
      !isOptionalHTTPSOrigin(data.video_cdn_base_url)
    ) {
      addRequiredIssue(
        ctx,
        'video_cdn_base_url',
        'Video CDN Base URL must be an HTTPS origin'
      )
    }

    if (data.type === CHANNEL_TYPE_ADVANCED_CUSTOM) {
      const advancedCustomConfig = parseAdvancedCustomConfig(
        data.advanced_custom
      )
      const advancedCustomError =
        validateAdvancedCustomConfig(advancedCustomConfig)
      if (advancedCustomError) {
        addRequiredIssue(ctx, 'advanced_custom', advancedCustomError.message)
      }
      if (
        advancedCustomConfigUsesRelativeUpstreamPath(advancedCustomConfig) &&
        !data.base_url?.trim()
      ) {
        addRequiredIssue(
          ctx,
          'base_url',
          'Base URL is required when an advanced route uses an upstream path'
        )
      }
      if (
        data.upstream_model_update_check_enabled === true &&
        !hasValidAdvancedCustomModelListRoute(advancedCustomConfig)
      ) {
        addRequiredIssue(
          ctx,
          'upstream_model_update_check_enabled',
          'OpenAI Models route is required to enable upstream model checks'
        )
      }
    }

    if ([3, 18, 21, 39, 41, 49].includes(data.type) && !data.other?.trim()) {
      addRequiredIssue(
        ctx,
        'other',
        'This channel type requires additional configuration'
      )
    }

    if (data.type === 57) {
      if (data.multi_key_mode && data.multi_key_mode !== 'single') {
        addRequiredIssue(
          ctx,
          'multi_key_mode',
          'Codex channels do not support batch creation'
        )
      }
      if (data.key?.trim() && !isCodexCredential(data.key)) {
        addRequiredIssue(
          ctx,
          'key',
          'Codex credential must be a JSON object with access_token and account_id'
        )
      }
    }

    if (
      data.type === 41 &&
      data.vertex_key_type === 'json' &&
      data.key?.trim() &&
      !isVertexJsonKey(data.key)
    ) {
      addRequiredIssue(
        ctx,
        'key',
        'Vertex AI service account key must be valid JSON'
      )
    }

    if (
      data.type === 41 &&
      data.vertex_key_type === 'api_key' &&
      data.multi_key_mode &&
      data.multi_key_mode !== 'single'
    ) {
      addRequiredIssue(
        ctx,
        'multi_key_mode',
        'Vertex AI API Key mode does not support batch creation'
      )
    }

    const protocol = normalizeHttpProtocol(data.http_protocol)
    const shards = data.http2_connection_shards ?? 1
    if (shards < 1 || shards > MAX_HTTP2_CONNECTION_SHARDS) {
      addRequiredIssue(
        ctx,
        'http2_connection_shards',
        ERROR_MESSAGES.INVALID_HTTP2_CONNECTION_SHARDS
      )
    }
    if (protocol === HTTP_PROTOCOL_HTTP1 && shards > 1) {
      addRequiredIssue(
        ctx,
        'http2_connection_shards',
        ERROR_MESSAGES.INVALID_HTTP1_WITH_SHARDS
      )
    }
  })

export type ChannelFormValues = z.infer<typeof channelFormSchema>

// ============================================================================
// Default Form Values
// ============================================================================

export const CHANNEL_FORM_DEFAULT_VALUES: ChannelFormValues = {
  name: '',
  type: 1,
  base_url: '',
  task_plugin_key: '',
  aihub_channel: 'h3-global',
  key: '',
  api_secret: '',
  material_access_key: '',
  material_secret_key: '',
  openai_organization: '',
  models: '',
  group: ['default'],
  model_mapping: '',
  priority: 0,
  weight: 0,
  test_model: '',
  auto_ban: 1,
  status: CHANNEL_STATUS.ENABLED,
  status_code_mapping: '',
  tag: '',
  remark: '',
  setting: '',
  param_override: '',
  header_override: '',
  settings: '{}',
  other: '',
  multi_key_mode: 'single',
  multi_key_type: 'random',
  batch_add_set_key_prefix_2_name: false,
  key_mode: 'append',
  // Channel extra settings
  force_format: false,
  thinking_to_content: false,
  proxy: '',
  upstream_request_id_header: '',
  http_protocol: HTTP_PROTOCOL_AUTO,
  http2_connection_shards: 1,
  tls_insecure_skip_verify: false,
  pass_through_body_enabled: false,
  responses_websocket_enabled: false,
  system_prompt: '',
  system_prompt_override: false,
  asset_base_url: '',
  asset_region: '',
  asset_project_name: '',
  asset_pool_id: '',
  video_cdn_base_url: '',
  // Type-specific settings
  is_enterprise_account: false,
  vertex_key_type: 'json',
  vertex_project_id: '',
  vertex_api_version: 'v1',
  aws_key_type: 'ak_sk',
  aws_api_type: 'invoke_model',
  azure_responses_version: '',
  // Field passthrough controls
  allow_service_tier: false,
  disable_store: false,
  allow_safety_identifier: false,
  allow_include_obfuscation: false,
  allow_inference_geo: false,
  allow_speed: false,
  claude_beta_query: false,
  ollama_openai_chat: false,
  disable_task_polling_sleep: false,
  disable_data_inspection: false,
  upstream_model_update_check_enabled: false,
  upstream_model_update_auto_sync_enabled: false,
  upstream_model_update_ignored_models: '',
  advanced_custom: '',
  plugin_config: {},
  plugin_config_draft: null,
}

// ============================================================================
// Transform Functions
// ============================================================================

/**
 * Transform Channel from API to Form default values
 */
export function transformChannelToFormDefaults(
  channel: Channel
): ChannelFormValues {
  // Parse channel extra settings from setting field
  let extraSettings = {
    task_plugin_key: '',
    task_extend_plugin_keys: [] as string[],
    request_plugins: [] as string[],
    aihub_channel: 'h3-global' as 'h3-global' | 'h3-cn' | 'h3-vod',
    force_format: false,
    thinking_to_content: false,
    proxy: '',
    upstream_request_id_header: '',
    http_protocol: HTTP_PROTOCOL_AUTO as 'auto' | 'http1',
    http2_connection_shards: 1,
    tls_insecure_skip_verify: false,
    pass_through_body_enabled: false,
    responses_websocket_enabled: false,
    system_prompt: '',
    system_prompt_override: false,
    asset_base_url: '',
    asset_region: '',
    asset_project_name: '',
    asset_pool_id: '',
    video_cdn_base_url: '',
  }

  if (channel.setting) {
    try {
      const parsed = JSON.parse(channel.setting)
      const protocol = normalizeHttpProtocol(parsed.http_protocol)
      const shards = normalizeHttp2ConnectionShards(
        parsed.http2_connection_shards
      )
      extraSettings = {
        task_plugin_key: parsed.task_plugin_key || '',
        task_extend_plugin_keys: readTaskExtendPluginKeys(channel.type, parsed),
        request_plugins: Array.isArray(parsed.request_plugins)
          ? parsed.request_plugins.filter(
              (id: unknown): id is string => typeof id === 'string'
            )
          : [],
        aihub_channel: ['h3-global', 'h3-cn', 'h3-vod'].includes(
          parsed.aihub_channel
        )
          ? parsed.aihub_channel
          : 'h3-global',
        force_format: parsed.force_format || false,
        thinking_to_content: parsed.thinking_to_content || false,
        proxy: parsed.proxy || '',
        upstream_request_id_header: parsed.upstream_request_id_header || '',
        http_protocol: protocol,
        http2_connection_shards: protocol === HTTP_PROTOCOL_HTTP1 ? 1 : shards,
        tls_insecure_skip_verify: parsed.tls_insecure_skip_verify === true,
        pass_through_body_enabled: parsed.pass_through_body_enabled || false,
        responses_websocket_enabled:
          parsed.responses_websocket_enabled === true,
        system_prompt: parsed.system_prompt || '',
        system_prompt_override: parsed.system_prompt_override || false,
        asset_base_url: parsed.asset_base_url || '',
        asset_region: parsed.asset_region || '',
        asset_project_name: parsed.asset_project_name || '',
        asset_pool_id: parsed.asset_pool_id || '',
        video_cdn_base_url: parsed.video_cdn_base_url || '',
      }
    } catch (error) {
      // eslint-disable-next-line no-console
      console.error('Failed to parse channel setting:', error)
    }
  }

  // Parse type-specific settings from settings field
  let vertexKeyType: 'json' | 'api_key' = 'json'
  let vertexProjectId = ''
  let vertexApiVersion: 'v1' | 'v1beta1' = 'v1'
  let azureResponsesVersion = ''
  let isEnterpriseAccount = false
  let awsKeyType: 'ak_sk' | 'api_key' = 'ak_sk'
  let awsApiType: 'invoke_model' | 'mantle' = 'invoke_model'
  let allowServiceTier = false
  let disableStore = false
  let allowSafetyIdentifier = false
  let allowIncludeObfuscation = false
  let allowInferenceGeo = false
  let allowSpeed = false
  let claudeBetaQuery = false
  let ollamaOpenAIChat = false
  let disableTaskPollingSleep = false
  let disableDataInspection = false
  let upstreamModelUpdateCheckEnabled = false
  let upstreamModelUpdateAutoSyncEnabled = false
  let upstreamModelUpdateIgnoredModels = ''
  let advancedCustom = ''
  let pluginConfig: Record<string, unknown> = {}

  if (channel.settings) {
    try {
      const parsed = JSON.parse(channel.settings)
      vertexKeyType = parsed.vertex_key_type || 'json'
      vertexProjectId = parsed.vertex_project_id || ''
      vertexApiVersion =
        parsed.vertex_api_version === 'v1beta1' ? 'v1beta1' : 'v1'
      azureResponsesVersion = parsed.azure_responses_version || ''
      isEnterpriseAccount = parsed.openrouter_enterprise === true
      awsKeyType = parsed.aws_key_type || 'ak_sk'
      awsApiType = parsed.aws_api_type || 'invoke_model'
      allowServiceTier = parsed.allow_service_tier === true
      disableStore = parsed.disable_store === true
      allowSafetyIdentifier = parsed.allow_safety_identifier === true
      allowIncludeObfuscation = parsed.allow_include_obfuscation === true
      allowInferenceGeo = parsed.allow_inference_geo === true
      allowSpeed = parsed.allow_speed === true
      claudeBetaQuery = parsed.claude_beta_query === true
      ollamaOpenAIChat = parsed.ollama_openai_chat === true
      disableTaskPollingSleep = parsed.disable_task_polling_sleep === true
      disableDataInspection = parsed.disable_data_inspection === true
      upstreamModelUpdateCheckEnabled =
        parsed.upstream_model_update_check_enabled === true
      upstreamModelUpdateAutoSyncEnabled =
        parsed.upstream_model_update_auto_sync_enabled === true
      upstreamModelUpdateIgnoredModels = Array.isArray(
        parsed.upstream_model_update_ignored_models
      )
        ? parsed.upstream_model_update_ignored_models.join(',')
        : ''
      if (parsed.advanced_custom) {
        advancedCustom = stringifyAdvancedCustomConfig(parsed.advanced_custom)
      }
      if (isJsonObjectValue(parsed.plugin_config)) {
        pluginConfig = parsed.plugin_config
      }
    } catch (error) {
      // eslint-disable-next-line no-console
      console.error('Failed to parse channel settings:', error)
    }
  }

  return {
    name: channel.name || '',
    type: channel.type,
    base_url: channel.base_url || '',
    key: '', // Never populate key from backend for security
    api_secret: '', // Secret only exists in temporary form state
    material_access_key: '', // Material credentials only exist in temporary form state
    material_secret_key: '',
    openai_organization: channel.openai_organization || '',
    models: channel.models || '',
    group: parseGroups(channel.group || 'default'),
    model_mapping: channel.model_mapping || '',
    priority: channel.priority || 0,
    weight: channel.weight || 0,
    test_model: channel.test_model || '',
    auto_ban: channel.auto_ban ?? 1,
    status: channel.status,
    status_code_mapping: channel.status_code_mapping || '',
    tag: channel.tag || '',
    remark: channel.remark || '',
    setting: channel.setting || '',
    param_override: channel.param_override || '',
    header_override: channel.header_override || '',
    settings: channel.settings || '{}',
    other: channel.other || '',
    multi_key_mode: 'single',
    multi_key_type: channel.channel_info.multi_key_mode || 'random',
    batch_add_set_key_prefix_2_name: false,
    key_mode: 'append', // Default to append mode for editing multi-key channels
    // Channel extra settings
    ...extraSettings,
    asset_project_name: [10025, 10027, 10028].includes(channel.type)
      ? extraSettings.asset_project_name || 'default'
      : extraSettings.asset_project_name,
    // Type-specific settings
    is_enterprise_account: isEnterpriseAccount,
    vertex_key_type: vertexKeyType,
    vertex_project_id: vertexProjectId,
    vertex_api_version: vertexApiVersion,
    azure_responses_version: azureResponsesVersion,
    aws_key_type: awsKeyType,
    aws_api_type: awsApiType,
    allow_service_tier: allowServiceTier,
    disable_store: disableStore,
    allow_include_obfuscation: allowIncludeObfuscation,
    allow_inference_geo: allowInferenceGeo,
    allow_speed: allowSpeed,
    claude_beta_query: claudeBetaQuery,
    ollama_openai_chat: ollamaOpenAIChat,
    disable_task_polling_sleep: disableTaskPollingSleep,
    disable_data_inspection: disableDataInspection,
    allow_safety_identifier: allowSafetyIdentifier,
    upstream_model_update_check_enabled: upstreamModelUpdateCheckEnabled,
    upstream_model_update_auto_sync_enabled: upstreamModelUpdateAutoSyncEnabled,
    upstream_model_update_ignored_models: upstreamModelUpdateIgnoredModels,
    advanced_custom: advancedCustom,
    plugin_config: pluginConfig,
    plugin_config_draft: null,
  }
}

/**
 * Build the setting JSON string from form extra settings
 */
export function buildSettingJSON(formData: ChannelFormValues): string {
  const settingObj: Record<string, unknown> = {
    task_plugin_key:
      formData.type === CHANNEL_TYPE_TASK_PLUGIN
        ? formData.task_plugin_key?.trim() || ''
        : undefined,
    task_extend_plugin_keys:
      formData.type === CHANNEL_TYPE_NEW_API &&
      formData.task_extend_plugin_keys?.length
        ? formData.task_extend_plugin_keys
        : undefined,
    request_plugins: formData.request_plugins?.length
      ? formData.request_plugins
      : undefined,
    aihub_channel:
      formData.type === CHANNEL_TYPE_TASK_PLUGIN &&
      formData.task_plugin_key === 'aihub'
        ? formData.aihub_channel || 'h3-global'
        : undefined,
    force_format: formData.force_format || false,
    thinking_to_content: formData.thinking_to_content || false,
    proxy: formData.proxy?.trim() || '',
    tls_insecure_skip_verify:
      formData.tls_insecure_skip_verify === true ? true : undefined,
    upstream_request_id_header:
      formData.upstream_request_id_header?.trim() || '',
    pass_through_body_enabled: formData.pass_through_body_enabled || false,
    // 仅允许支持 Responses WebSocket 的渠道持久化该开关，避免表单状态
    // 在切换渠道类型后把无效配置带入上游请求。
    responses_websocket_enabled:
      (supportsResponsesWebSocket(formData.type) ||
        formData.type === CHANNEL_TYPE_TASK_PLUGIN) &&
      formData.responses_websocket_enabled === true,
    system_prompt: formData.system_prompt || '',
    system_prompt_override: formData.system_prompt_override || false,
  }
  if (formData.type === 10020) {
    settingObj.asset_base_url = normalizeBaseUrl(formData.asset_base_url)
    settingObj.video_cdn_base_url = normalizeBaseUrl(
      formData.video_cdn_base_url
    )
  }
  if (formData.type === 10021 && formData.asset_region?.trim()) {
    settingObj.asset_region = formData.asset_region.trim()
  }
  if (formData.type === 10023) {
    settingObj.asset_base_url = normalizeBaseUrl(formData.asset_base_url)
    settingObj.asset_region = formData.asset_region?.trim() || 'ap-southeast-1'
    settingObj.asset_project_name = formData.asset_project_name?.trim() || ''
    settingObj.video_cdn_base_url = normalizeBaseUrl(
      formData.video_cdn_base_url
    )
  }
  if (
    formData.type === 10025 ||
    formData.type === 10027 ||
    formData.type === 10028
  ) {
    settingObj.asset_base_url = normalizeBaseUrl(formData.asset_base_url)
    settingObj.asset_region = formData.asset_region?.trim() || 'cn-beijing'
    settingObj.asset_project_name =
      formData.asset_project_name?.trim() || 'default'
  }
  if (formData.type === 10022) {
    settingObj.asset_base_url = normalizeBaseUrl(formData.asset_base_url)
    settingObj.asset_pool_id = formData.asset_pool_id?.trim() || ''
  }
  if (formData.type === 10026) {
    settingObj.asset_region = formData.asset_region?.trim() || 'cn-beijing'
  }

  const protocol = normalizeHttpProtocol(formData.http_protocol)
  const shards =
    protocol === HTTP_PROTOCOL_HTTP1
      ? 1
      : normalizeHttp2ConnectionShards(formData.http2_connection_shards)

  // Omit defaults so unchanged channels keep equivalent JSON.
  if (protocol === HTTP_PROTOCOL_HTTP1) {
    settingObj.http_protocol = HTTP_PROTOCOL_HTTP1
  } else if (shards > 1) {
    settingObj.http2_connection_shards = shards
  }
  return JSON.stringify(settingObj)
}

/**
 * Build the settings JSON string (for type-specific config like vertex_key_type)
 */
function buildSettingsJSON(formData: ChannelFormValues): string {
  let settingsObj: Record<string, unknown> = {}

  // Try to parse existing settings first
  if (formData.settings && formData.settings !== '{}') {
    try {
      settingsObj = JSON.parse(formData.settings)
    } catch (error) {
      // eslint-disable-next-line no-console
      console.error('Failed to parse existing settings:', error)
    }
  }

  // Add vertex_key_type for Vertex AI channels (type 41)
  if (formData.type === 41) {
    settingsObj.vertex_key_type = formData.vertex_key_type || 'json'
    const vertexProjectId = formData.vertex_project_id?.trim()
    if (settingsObj.vertex_key_type === 'api_key' && vertexProjectId) {
      settingsObj.vertex_project_id = vertexProjectId
    } else {
      delete settingsObj.vertex_project_id
    }
    settingsObj.vertex_api_version = formData.vertex_api_version || 'v1'
  } else {
    delete settingsObj.vertex_key_type
    delete settingsObj.vertex_project_id
    delete settingsObj.vertex_api_version
  }

  // Add azure_responses_version for Azure channels (type 3)
  if (formData.type === 3 && formData.azure_responses_version) {
    settingsObj.azure_responses_version = formData.azure_responses_version
  } else if ('azure_responses_version' in settingsObj) {
    delete settingsObj.azure_responses_version
  }

  // Add enterprise account setting for OpenRouter (type 20)
  if (formData.type === 20) {
    settingsObj.openrouter_enterprise = formData.is_enterprise_account === true
  } else if ('openrouter_enterprise' in settingsObj) {
    delete settingsObj.openrouter_enterprise
  }

  // AWS interface selection is opt-in; existing channels retain InvokeModel.
  if (formData.type === 33) {
    settingsObj.aws_key_type = formData.aws_key_type || 'ak_sk'
    settingsObj.aws_api_type = formData.aws_api_type || 'invoke_model'
  } else {
    delete settingsObj.aws_key_type
    delete settingsObj.aws_api_type
  }

  // Field passthrough controls:
  // - OpenAI, Anthropic, Codex, and New API: allow_service_tier
  // - OpenAI request fields: OpenAI, Codex, and New API
  // - Claude request fields: Anthropic and New API
  if (FIELD_PASSTHROUGH_TYPES.has(formData.type)) {
    settingsObj.allow_service_tier = formData.allow_service_tier === true
  } else if ('allow_service_tier' in settingsObj) {
    delete settingsObj.allow_service_tier
  }

  if (OPENAI_FIELD_PASSTHROUGH_TYPES.has(formData.type)) {
    settingsObj.disable_store = formData.disable_store === true
    settingsObj.allow_safety_identifier =
      formData.allow_safety_identifier === true
    settingsObj.allow_include_obfuscation =
      formData.allow_include_obfuscation === true
  } else {
    if ('disable_store' in settingsObj) {
      delete settingsObj.disable_store
    }
    if ('allow_safety_identifier' in settingsObj) {
      delete settingsObj.allow_safety_identifier
    }
    if ('allow_include_obfuscation' in settingsObj) {
      delete settingsObj.allow_include_obfuscation
    }
  }

  if (
    OPENAI_FIELD_PASSTHROUGH_TYPES.has(formData.type) ||
    CLAUDE_FIELD_PASSTHROUGH_TYPES.has(formData.type)
  ) {
    settingsObj.allow_inference_geo = formData.allow_inference_geo === true
  } else if ('allow_inference_geo' in settingsObj) {
    delete settingsObj.allow_inference_geo
  }

  if (CLAUDE_FIELD_PASSTHROUGH_TYPES.has(formData.type)) {
    settingsObj.allow_speed = formData.allow_speed === true
  } else if ('allow_speed' in settingsObj) {
    delete settingsObj.allow_speed
  }

  // Only the Anthropic adaptor supports forcing the Claude beta query.
  if (formData.type === 14) {
    settingsObj.claude_beta_query = formData.claude_beta_query === true
  } else if ('claude_beta_query' in settingsObj) {
    delete settingsObj.claude_beta_query
  }

  // Only the Ollama adaptor can switch chat completions to the OpenAI-compatible endpoint.
  if (formData.type === CHANNEL_TYPE_OLLAMA) {
    settingsObj.ollama_openai_chat = formData.ollama_openai_chat === true
  } else if ('ollama_openai_chat' in settingsObj) {
    delete settingsObj.ollama_openai_chat
  }

  settingsObj.disable_task_polling_sleep =
    formData.disable_task_polling_sleep === true

  if (formData.type === 17) {
    settingsObj.disable_data_inspection =
      formData.disable_data_inspection === true
  } else if ('disable_data_inspection' in settingsObj) {
    delete settingsObj.disable_data_inspection
  }

  // Plugin channels may expose model listing through their bound provider.
  if (
    MODEL_FETCHABLE_TYPES.has(formData.type) ||
    formData.type === CHANNEL_TYPE_TASK_PLUGIN
  ) {
    settingsObj.upstream_model_update_check_enabled =
      formData.upstream_model_update_check_enabled === true
    settingsObj.upstream_model_update_auto_sync_enabled =
      settingsObj.upstream_model_update_check_enabled === true &&
      formData.upstream_model_update_auto_sync_enabled === true
    settingsObj.upstream_model_update_ignored_models = [
      ...new Set(
        String(formData.upstream_model_update_ignored_models || '')
          .split(',')
          .map((model) => model.trim())
          .filter(Boolean)
      ),
    ]
    if (
      !Array.isArray(settingsObj.upstream_model_update_last_detected_models) ||
      settingsObj.upstream_model_update_check_enabled !== true
    ) {
      settingsObj.upstream_model_update_last_detected_models = []
    }
    if (typeof settingsObj.upstream_model_update_last_check_time !== 'number') {
      settingsObj.upstream_model_update_last_check_time = 0
    }
  }

  if (formData.type === CHANNEL_TYPE_ADVANCED_CUSTOM) {
    const advancedCustomConfig = parseAdvancedCustomConfig(
      formData.advanced_custom
    )
    if (advancedCustomConfig) {
      settingsObj.advanced_custom = advancedCustomConfig
    }
  } else if ('advanced_custom' in settingsObj) {
    delete settingsObj.advanced_custom
  }

  // Only set values are kept; the plugin's defaults apply to the rest.
  if (
    formData.type === CHANNEL_TYPE_TASK_PLUGIN &&
    Object.keys(formData.plugin_config ?? {}).length > 0
  ) {
    settingsObj.plugin_config = formData.plugin_config
  } else {
    delete settingsObj.plugin_config
  }

  return JSON.stringify(settingsObj)
}

function normalizeBaseUrl(value: string | undefined): string {
  return String(value || '')
    .trim()
    .replace(/\/+$/, '')
}

/**
 * Transform form data to API payload for creating channel
 */
export function transformFormDataToCreatePayload(formData: ChannelFormValues): {
  mode: 'single' | 'batch' | 'multi_to_single'
  multi_key_mode?: 'random' | 'polling'
  batch_add_set_key_prefix_2_name?: boolean
  channel: Partial<Channel>
} {
  const mode = formData.multi_key_mode || 'single'
  const normalizedStatusCodeMapping = normalizeStatusCodeMapping(
    formData.status_code_mapping
  )

  let key = formData.key
  if (formData.type === 10021) {
    key = `${formData.key.trim()}|${formData.api_secret?.trim() || ''}`
  } else if (formData.type === 10022 || formData.type === 10023) {
    key = `${formData.key.trim()}|${formData.material_access_key?.trim() || ''}|${formData.material_secret_key?.trim() || ''}`
  }

  const channel: Partial<Channel> = {
    name: formData.name,
    type: formData.type,
    base_url: normalizeBaseUrl(formData.base_url) || null,
    key,
    openai_organization: formData.openai_organization || null,
    models: formData.models,
    group: formatGroups(formData.group),
    model_mapping: formData.model_mapping || null,
    priority: formData.priority || null,
    weight: formData.weight || null,
    test_model: formData.test_model || null,
    auto_ban: formData.auto_ban ?? 1,
    status: formData.status,
    status_code_mapping: normalizedStatusCodeMapping || null,
    tag: formData.tag || null,
    remark: formData.remark || '',
    setting: buildSettingJSON(formData),
    param_override: formData.param_override || null,
    header_override: formData.header_override || null,
    settings: buildSettingsJSON(formData),
    other: formData.other || '',
  }

  // Clean up empty strings to null for optional fields
  Object.keys(channel).forEach((key) => {
    if (channel[key as keyof typeof channel] === '') {
      ;(channel as Record<string, unknown>)[key] = null
    }
  })

  return {
    mode,
    multi_key_mode:
      mode === 'multi_to_single' ? formData.multi_key_type : undefined,
    batch_add_set_key_prefix_2_name:
      mode === 'batch' ? formData.batch_add_set_key_prefix_2_name : undefined,
    channel,
  }
}

/**
 * Transform form data to API payload for updating channel
 */
export function transformFormDataToUpdatePayload(
  formData: ChannelFormValues,
  channelId: number
): ChannelUpdatePayload {
  const normalizedStatusCodeMapping = normalizeStatusCodeMapping(
    formData.status_code_mapping
  )

  const payload: ChannelUpdatePayload = {
    id: channelId,
    name: formData.name,
    type: formData.type,
    base_url: normalizeBaseUrl(formData.base_url) || null,
    openai_organization: formData.openai_organization || null,
    models: formData.models,
    group: formatGroups(formData.group),
    model_mapping: formData.model_mapping || null,
    priority: formData.priority ?? 0,
    weight: formData.weight ?? 0,
    test_model: formData.test_model || null,
    auto_ban: formData.auto_ban ?? 1,
    status_code_mapping: normalizedStatusCodeMapping || null,
    tag: formData.tag || null,
    remark: formData.remark || '',
    setting: buildSettingJSON(formData),
    param_override: formData.param_override || null,
    header_override: formData.header_override || null,
    settings: buildSettingsJSON(formData),
    other: formData.other || '',
  }

  // Only include key if it was changed (not empty)
  if (formData.type === 10021) {
    if (formData.key?.trim() && formData.api_secret?.trim()) {
      payload.key = `${formData.key.trim()}|${formData.api_secret.trim()}`
    }
  } else if (formData.type === 10022 || formData.type === 10023) {
    if (formData.key?.trim()) {
      payload.video_api_key = formData.key.trim()
    }
    if (formData.material_access_key?.trim()) {
      payload.material_access_key = formData.material_access_key.trim()
    }
    if (formData.material_secret_key?.trim()) {
      payload.material_secret_key = formData.material_secret_key.trim()
    }
  } else if (formData.key && formData.key.trim()) {
    payload.key = formData.key
  }

  // Clean up empty strings to null for optional fields
  Object.keys(payload).forEach((key) => {
    if (payload[key as keyof typeof payload] === '') {
      ;(payload as Record<string, unknown>)[key] = null
    }
  })

  // Send explicit empty strings for nullable fields so GORM updates can clear them.
  payload.base_url = normalizeBaseUrl(formData.base_url) || ''
  payload.openai_organization = formData.openai_organization || ''
  payload.test_model = formData.test_model || ''
  payload.tag = formData.tag || ''
  payload.remark = formData.remark || ''
  payload.model_mapping = formData.model_mapping || ''
  payload.status_code_mapping = normalizedStatusCodeMapping || ''
  payload.param_override = formData.param_override || ''
  payload.header_override = formData.header_override || ''

  return payload
}

// ============================================================================
// Validation Helpers
// ============================================================================

/**
 * Validate JSON string
 */
export function validateJSON(value: string): boolean {
  if (!value || value.trim() === '') return true
  try {
    JSON.parse(value)
    return true
  } catch {
    return false
  }
}

/**
 * Validate model mapping format
 */
export function validateModelMapping(value: string): boolean {
  if (!value || value.trim() === '') return true
  return validateJSON(value)
}

/**
 * Parse models string to array
 */
export function parseModels(models: string): string[] {
  if (!models) return []
  return models
    .split(',')
    .map((m) => m.trim())
    .filter((m) => m.length > 0)
}

/**
 * Parse groups string to array
 */
export function parseGroups(groups: string): string[] {
  if (!groups) return []
  return groups
    .split(',')
    .map((g) => g.trim())
    .filter((g) => g.length > 0)
}

/**
 * Format models array to string
 */
export function formatModels(models: string[]): string {
  return models.join(',')
}

/**
 * Format groups array to string
 */
export function formatGroups(groups: string[]): string {
  return groups.join(',')
}
