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
 * Utility functions for usage logs feature
 */
import {
  getAllLogs,
  getManagedLogs,
  getUserLogs,
  getAllMidjourneyLogs,
  getManagedMidjourneyLogs,
  getUserMidjourneyLogs,
  getAllTaskLogs,
  getManagedTaskLogs,
  getUserTaskLogs,
  getMaterialLogs,
  getSeedanceTaskLogs,
} from '../api'
import {
  LOG_TYPES,
  DISPLAYABLE_LOG_TYPES,
  TIMING_LOG_TYPES,
} from '../constants'
import type {
  GetLogsParams,
  GetLogsResponse,
  FetchLogsConfig,
  GetMidjourneyLogsParams,
  GetTaskLogsParams,
  GetMaterialLogsParams,
  LogsDataScope,
  GetSeedanceTaskLogsParams,
  MaterialLog,
} from '../types'

export { buildQueryParams } from './query-params'

/** 素材日志保留内部唯一键供详情定位，展示及复制统一使用原始请求 ID。 */
export function getMaterialLogRequestId(
  log: Pick<MaterialLog, 'request_id' | 'action'>
): string {
  if (log.action === 'ReuploadAsset') {
    return log.request_id.split(':reupload:', 1)[0]
  }
  if (log.action === 'AssetPollTimeout') {
    return log.request_id.split(':poll-timeout:', 1)[0]
  }
  return log.request_id
}

// ============================================================================
// Type Checkers & Utilities
// ============================================================================

/**
 * Check if log type is displayable (has detailed info)
 */
export function isDisplayableLogType(type: number): boolean {
  return (DISPLAYABLE_LOG_TYPES as readonly number[]).includes(type)
}

/**
 * Check if log type shows timing info
 */
export function isTimingLogType(type: number): boolean {
  return (TIMING_LOG_TYPES as readonly number[]).includes(type)
}

/**
 * Get log type configuration by type number
 */
export function getLogTypeConfig(type: number) {
  return LOG_TYPES.find((t) => t.value === type) || LOG_TYPES[0]
}

/**
 * Check if log uses per-call billing
 */
export function isPerCallBilling(modelPrice?: number): boolean {
  return (modelPrice ?? 0) > 0
}

/**
 * Get default time range (today 00:00:00 to now + 1 hour)
 */
export function getDefaultTimeRange(): { start: Date; end: Date } {
  const now = new Date()
  const start = new Date(now)
  start.setHours(0, 0, 0, 0)
  const end = new Date(now.getTime() + 3600 * 1000) // +1 hour

  return { start, end }
}

export function getDefaultSeedanceTimeRange(): { start: Date; end: Date } {
  const now = new Date()
  const start = new Date(now)
  start.setHours(0, 0, 0, 0)
  const end = new Date(now)
  end.setHours(23, 59, 59, 999)
  return { start, end }
}

/**
 * Convert milliseconds timestamp to seconds for API
 */
function timestampToSeconds(ms: number): number {
  return Math.floor(ms / 1000)
}

/**
 * Build time range parameters with default values
 * Shared logic for all log types
 */
function buildTimeRangeParams(
  searchParams: Record<string, unknown>,
  useMilliseconds: boolean
): { start_timestamp?: number; end_timestamp?: number } {
  const hasTimeParams = searchParams.startTime ?? searchParams.endTime
  const defaultTimeRange = !hasTimeParams ? getDefaultTimeRange() : null

  const convertTimestamp = (timestamp: number) =>
    useMilliseconds ? timestamp : timestampToSeconds(timestamp)

  const getTimestamp = (paramTime?: unknown, defaultTime?: Date) => {
    const time = (paramTime as number) || defaultTime?.getTime()
    return time ? convertTimestamp(time) : undefined
  }

  return {
    start_timestamp: getTimestamp(
      searchParams.startTime,
      defaultTimeRange?.start
    ),
    end_timestamp: getTimestamp(searchParams.endTime, defaultTimeRange?.end),
  }
}

/**
 * Build base parameters with time range (for drawing and task logs)
 * @param useMilliseconds - Whether to use millisecond timestamps (true for drawing logs, false for task logs)
 */
export function buildBaseParams(config: {
  page: number
  pageSize: number
  searchParams: Record<string, unknown>
  useMilliseconds?: boolean
  includeChannel?: boolean
}): {
  p: number
  page_size: number
  channel_id?: string
  start_timestamp?: number
  end_timestamp?: number
} {
  const {
    page,
    pageSize,
    searchParams,
    useMilliseconds = false,
    includeChannel = false,
  } = config

  return {
    p: page,
    page_size: pageSize,
    ...(includeChannel && searchParams.channel
      ? {
          channel_id: String(searchParams.channel),
        }
      : {}),
    ...buildTimeRangeParams(searchParams, useMilliseconds),
  }
}

/**
 * Build API params from search params and column filters (for common logs)
 */
export function buildApiParams(config: {
  page: number
  pageSize: number
  searchParams: Record<string, unknown>
  columnFilters?: Array<{ id: string; value: unknown }>
  dataScope: LogsDataScope
}): GetLogsParams {
  const { page, pageSize, searchParams, columnFilters = [], dataScope } = config
  const showUserFields = dataScope !== 'self'
  const showAdminFields = dataScope === 'all'

  // Helper to process type parameter (single value from array)
  const processType = (value: unknown): number | undefined => {
    const parseType = (raw: unknown): number | undefined => {
      const type = Number(raw)
      return Number.isFinite(type) ? type : undefined
    }

    if (Array.isArray(value) && value.length === 1) {
      return parseType(value[0])
    }
    if (typeof value === 'string' && value !== '') {
      return parseType(value)
    }
    return undefined
  }

  // Build base params from search params
  const params: GetLogsParams = {
    p: page,
    page_size: pageSize,
    ...(searchParams.type ? { type: processType(searchParams.type) } : {}),
    ...(searchParams.model ? { model_name: String(searchParams.model) } : {}),
    ...(searchParams.token ? { token_name: String(searchParams.token) } : {}),
    ...(searchParams.group ? { group: String(searchParams.group) } : {}),
    ...(showAdminFields && searchParams.channel
      ? { channel: Number(searchParams.channel) || 0 }
      : {}),
    ...(showUserFields && searchParams.username
      ? { username: String(searchParams.username) }
      : {}),
    ...(showUserFields && Number(searchParams.userId) > 0
      ? { user_id: Number(searchParams.userId) }
      : {}),
    ...(searchParams.requestId
      ? { request_id: String(searchParams.requestId) }
      : {}),
    ...(showAdminFields && searchParams.upstreamRequestId
      ? { upstream_request_id: String(searchParams.upstreamRequestId) }
      : {}),
    ...buildTimeRangeParams(searchParams, false),
  }

  // Override with column filters if present
  if (columnFilters.length > 0) {
    columnFilters.forEach(({ id, value }) => {
      if (value === undefined || value === null || value === '') return

      switch (id) {
        case 'type':
          params.type = processType(value)
          break
        case 'model_name':
          params.model_name = String(value)
          break
        case 'token_name':
          params.token_name = String(value)
          break
        case 'group':
          params.group = String(value)
          break
        case 'channel':
          if (showAdminFields) params.channel = Number(value) || 0
          break
        case 'username':
          if (showUserFields) params.username = String(value)
          break
      }
    })
  }

  return params
}

/**
 * 构造使用日志统计的稳定筛选键；分页不影响统计结果，因此不进入查询键。
 */
export function buildLogStatsQueryKey(
  searchParams: Record<string, unknown>
): Record<string, unknown> {
  return {
    type: searchParams.type,
    model: searchParams.model,
    token: searchParams.token,
    group: searchParams.group,
    channel: searchParams.channel,
    username: searchParams.username,
    userId: searchParams.userId,
    requestId: searchParams.requestId,
    upstreamRequestId: searchParams.upstreamRequestId,
    startTime: searchParams.startTime,
    endTime: searchParams.endTime,
  }
}

/**
 * 构造公共日志筛选条件的比较键，用于区分路由查询和原条件刷新。
 */
export function buildCommonLogSearchKey(
  searchParams: Record<string, unknown>
): string {
  return Object.values(buildLogStatsQueryKey(searchParams))
    .map((value) =>
      Array.isArray(value) ? value.join(',') : String(value ?? '')
    )
    .join('\u001f')
}

export function buildSeedanceLogSearchKey(
  searchParams: Record<string, unknown>
): string {
  return [
    searchParams.page ?? 1,
    searchParams.pageSize,
    searchParams.startTime,
    searchParams.endTime,
    searchParams.model,
    searchParams.group,
    searchParams.token,
    searchParams.username,
    searchParams.filter,
    searchParams.requestId,
    searchParams.upstreamTaskId,
    searchParams.channel,
    searchParams.status,
    searchParams.videoType,
  ]
    .map((value) => String(value ?? ''))
    .join('\u001f')
}

/** 素材 QPM 只联动列表的业务条件，时间范围由服务端固定为最近 24 小时和 60 秒。 */
export function buildMaterialLogFilterParams(
  searchParams: Record<string, unknown>
): Omit<
  GetMaterialLogsParams,
  'p' | 'page_size' | 'start_timestamp' | 'end_timestamp'
> {
  return {
    ...(searchParams.requestId
      ? { request_id: String(searchParams.requestId) }
      : {}),
    ...(searchParams.publicAssetId
      ? { public_asset_id: String(searchParams.publicAssetId) }
      : {}),
    ...(searchParams.channel
      ? { channel_id: String(searchParams.channel) }
      : {}),
    ...(searchParams.username
      ? { username: String(searchParams.username) }
      : {}),
    ...(searchParams.outcome
      ? {
          outcome: String(
            searchParams.outcome
          ) as GetMaterialLogsParams['outcome'],
        }
      : {}),
  }
}

// ============================================================================
// Data Fetching
// ============================================================================

/**
 * Fetch logs based on category type
 */
export async function fetchLogsByCategory(
  config: FetchLogsConfig
): Promise<GetLogsResponse> {
  const {
    logCategory,
    dataScope,
    page,
    pageSize,
    searchParams,
    columnFilters,
    cursor,
    cursorMode,
  } = config

  if (logCategory === 'video' || logCategory === 'seedance') {
    const defaultRange = getDefaultSeedanceTimeRange()
    const params: GetSeedanceTaskLogsParams = {
      p: page,
      page_size: pageSize,
      start_timestamp: timestampToSeconds(
        Number(searchParams.startTime) || defaultRange.start.getTime()
      ),
      end_timestamp: timestampToSeconds(
        Number(searchParams.endTime) || defaultRange.end.getTime()
      ),
      ...(searchParams.model ? { model_name: String(searchParams.model) } : {}),
      ...(searchParams.group ? { group: String(searchParams.group) } : {}),
      ...(searchParams.token ? { token_name: String(searchParams.token) } : {}),
      ...(searchParams.filter ? { task_id: String(searchParams.filter) } : {}),
      ...(searchParams.requestId
        ? { request_id: String(searchParams.requestId) }
        : {}),
      ...(dataScope === 'all' && searchParams.upstreamTaskId
        ? { upstream_task_id: String(searchParams.upstreamTaskId) }
        : {}),
      ...(searchParams.status
        ? {
            status: String(
              searchParams.status
            ) as GetSeedanceTaskLogsParams['status'],
          }
        : {}),
      ...(dataScope !== 'self' && searchParams.username
        ? { username: String(searchParams.username) }
        : {}),
      ...(dataScope === 'all' && searchParams.channel
        ? { channel_id: String(searchParams.channel) }
        : {}),
      ...(searchParams.videoType
        ? {
            type: String(
              searchParams.videoType
            ) as GetSeedanceTaskLogsParams['type'],
          }
        : {}),
    }
    return await getSeedanceTaskLogs(params, dataScope)
  }

  if (logCategory === 'common') {
    const params = buildApiParams({
      page,
      pageSize,
      searchParams,
      columnFilters,
      dataScope,
    })
    if (cursorMode) {
      params.cursor_mode = 1
      if (cursor) params.cursor = cursor
    }
    if (dataScope === 'all') return await getAllLogs(params)
    if (dataScope === 'managed') return await getManagedLogs(params)
    return await getUserLogs(params)
  }

  if (logCategory === 'material') {
    const params: GetMaterialLogsParams = {
      p: page,
      page_size: pageSize,
      ...buildTimeRangeParams(searchParams, false),
      ...buildMaterialLogFilterParams(searchParams),
    }
    return await getMaterialLogs(params)
  }

  // For drawing and task logs
  const baseParams = buildBaseParams({
    page,
    pageSize,
    searchParams,
    useMilliseconds: logCategory === 'drawing',
    includeChannel: dataScope === 'all',
  })

  const paramsWithFilter = {
    ...baseParams,
    ...(logCategory === 'drawing'
      ? {
          mj_id: searchParams.filter as string | undefined,
          ...(dataScope !== 'self' && searchParams.username
            ? { username: String(searchParams.username) }
            : {}),
        }
      : {}),
    ...(logCategory === 'task'
      ? {
          task_id: searchParams.filter as string | undefined,
          request_id: searchParams.requestId as string | undefined,
          ...(dataScope !== 'self' && searchParams.username
            ? { username: String(searchParams.username) }
            : {}),
          ...(dataScope !== 'self' && searchParams.status
            ? {
                status: String(
                  searchParams.status
                ) as GetTaskLogsParams['status'],
              }
            : {}),
        }
      : {}),
  }

  if (logCategory === 'drawing') {
    const params = paramsWithFilter as GetMidjourneyLogsParams
    if (dataScope === 'all') return await getAllMidjourneyLogs(params)
    if (dataScope === 'managed') return await getManagedMidjourneyLogs(params)
    return await getUserMidjourneyLogs(params)
  }

  // task logs
  const params = paramsWithFilter as GetTaskLogsParams
  if (dataScope === 'all') return await getAllTaskLogs(params)
  if (dataScope === 'managed') return await getManagedTaskLogs(params)
  return await getUserTaskLogs(params)
}
