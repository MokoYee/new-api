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
import { api, getFreshAuthHeaders, type ApiRequestConfig } from '@/lib/api'
import { createServerError } from '@/lib/server-error-message'

import type { UsageLog } from './data/schema'
import { buildQueryParams } from './lib/query-params'
import { parseTaskArtifactsResponse } from './lib/task-artifacts'
import type {
  TaskArtifactsResponse,
  GetLogsParams,
  GetLogsResponse,
  GetLogStatsParams,
  GetLogStatsResponse,
  GetMaterialLogDetailResponse,
  GetMaterialLogQPMStatsResponse,
  GetMaterialLogsParams,
  GetMidjourneyLogsParams,
  GetTaskLogsParams,
  GetUsageStatsResponse,
  UsageChannelStatsRow,
  UsageStatsParams,
  UsageStatsReportType,
  UsageStatsDataScope,
  UsageSummaryStatsRow,
  UsageUserStatsRow,
  UserInfo,
  LogsDataScope,
  GetSeedanceTaskLogsParams,
  GetSeedanceTaskLogsResponse,
} from './types'

const taskArtifactRequestConfig = {
  skipBusinessError: true,
  skipErrorHandler: true,
} satisfies ApiRequestConfig

export async function getTaskArtifacts(taskId: string) {
  const response = await api.get<TaskArtifactsResponse>(
    `/api/task/${encodeURIComponent(taskId)}/artifacts`,
    taskArtifactRequestConfig
  )
  return parseTaskArtifactsResponse(response.data)
}

// ============================================================================
// Generic API Helpers
// ============================================================================

function buildApiPath(endpoint: string, dataScope: LogsDataScope): string {
  if (dataScope === 'all') return endpoint
  return `${endpoint}/${dataScope}`
}

async function fetchLogs<T>(
  endpoint: string,
  params: T,
  dataScope: LogsDataScope
): Promise<GetLogsResponse> {
  const paramRecord = params as unknown as Record<string, unknown>
  const queryParams = buildQueryParams({
    p: paramRecord.p || 1,
    page_size: paramRecord.page_size || 20,
    ...params,
  })
  const path = buildApiPath(endpoint, dataScope)
  const res = await api.get(`${path}?${queryParams}`)
  return res.data
}

async function fetchLogStats<T>(
  endpoint: string,
  params: T,
  dataScope: LogsDataScope
): Promise<GetLogStatsResponse> {
  const queryParams = buildQueryParams(
    params as unknown as Record<string, unknown>
  )
  const path = buildApiPath(endpoint, dataScope)
  const res = await api.get(`${path}/stat?${queryParams}`)
  return res.data
}

// ============================================================================
// Common Log APIs
// ============================================================================

export const getAllLogs = (params: GetLogsParams = {}) =>
  fetchLogs('/api/log', params, 'all')

export const getManagedLogs = (params: GetLogsParams = {}) =>
  fetchLogs('/api/log', params, 'managed')

export const getUserLogs = (
  params: Omit<GetLogsParams, 'username' | 'channel'> = {}
) => fetchLogs('/api/log', params, 'self')

export const getLogStats = (params: GetLogStatsParams = {}) =>
  fetchLogStats('/api/log', params, 'all')

export const getManagedLogStats = (params: GetLogStatsParams = {}) =>
  fetchLogStats('/api/log', params, 'managed')

export const getUserLogStats = (
  params: Omit<GetLogStatsParams, 'username' | 'channel'> = {}
) => fetchLogStats('/api/log', params, 'self')

/**
 * 流式导出符合筛选条件的日志。服务端逐行返回日志对象，最后返回成功结果。
 */
export async function exportLogs(
  params: GetLogsParams,
  dataScope: LogsDataScope,
  options: { signal: AbortSignal; onLog: (log: UsageLog) => void }
): Promise<number> {
  const queryParams = buildQueryParams(
    params as unknown as Record<string, unknown>
  )
  const response = await fetch(
    `${buildApiPath('/api/log', dataScope)}/export?${queryParams}`,
    {
      credentials: 'include',
      headers: await getFreshAuthHeaders(),
      signal: options.signal,
    }
  )
  if (!response.ok || !response.body) {
    const body: unknown = await response.json().catch(() => null)
    throw createServerError(body ?? { status: response.status })
  }

  const reader = response.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  let result: { success?: unknown; data?: { count?: number } } | null = null
  for (;;) {
    const { done, value } = await reader.read()
    buffer += done ? decoder.decode() : decoder.decode(value, { stream: true })
    const lines = buffer.split('\n')
    buffer = done ? '' : (lines.pop() ?? '')
    for (const line of lines) {
      if (!line.trim()) continue
      let parsed: unknown
      try {
        parsed = JSON.parse(line)
      } catch {
        throw createServerError(null)
      }
      if (
        typeof parsed === 'object' &&
        parsed !== null &&
        'success' in parsed &&
        typeof parsed.success === 'boolean'
      ) {
        result = parsed as { success: boolean; data?: { count?: number } }
      } else {
        options.onLog(parsed as UsageLog)
      }
    }
    if (done) break
  }
  if (result?.success !== true) {
    throw createServerError(result)
  }
  return result.data?.count ?? 0
}

export async function getLogModelOptions(): Promise<{
  success: boolean
  message?: string
  data?: string[]
}> {
  const res = await api.get('/api/log/models', {
    skipBusinessError: true,
    skipErrorHandler: true,
  })
  return res.data
}

export async function getUserInfo(
  userId: number
): Promise<{ success: boolean; message?: string; data?: UserInfo }> {
  const res = await api.get(`/api/user/${userId}`)
  return res.data
}

// ============================================================================
// MjProxy (Drawing) Logs API
// ============================================================================

export const getAllMidjourneyLogs = (params: GetMidjourneyLogsParams) =>
  fetchLogs('/api/mj', params, 'all')

export const getManagedMidjourneyLogs = (params: GetMidjourneyLogsParams) =>
  fetchLogs('/api/mj', params, 'managed')

export const getUserMidjourneyLogs = (params: GetMidjourneyLogsParams) =>
  fetchLogs('/api/mj', params, 'self')

// ============================================================================
// Task Logs API
// ============================================================================

export const getAllTaskLogs = (params: GetTaskLogsParams) =>
  fetchLogs('/api/task', params, 'all')

export const getManagedTaskLogs = (params: GetTaskLogsParams) =>
  fetchLogs('/api/task', params, 'managed')

export const getUserTaskLogs = (params: GetTaskLogsParams) =>
  fetchLogs('/api/task', params, 'self')

// ============================================================================
// Seedance Task Logs API
// ============================================================================

export async function getSeedanceTaskLogs(
  params: GetSeedanceTaskLogsParams,
  dataScope: LogsDataScope
): Promise<GetSeedanceTaskLogsResponse> {
  const queryParams = buildQueryParams(params as Record<string, unknown>)
  const path = buildApiPath('/api/video-task-log', dataScope)
  const res = await api.get(`${path}?${queryParams}`)
  return res.data
}

// ============================================================================
// Material Library Logs API (admin only)
// ============================================================================

export const getMaterialLogs = (params: GetMaterialLogsParams) =>
  fetchLogs('/api/video-material-log/', params, 'all')

export async function getMaterialLogQPMStats(
  params: Omit<
    GetMaterialLogsParams,
    'p' | 'page_size' | 'start_timestamp' | 'end_timestamp'
  >
): Promise<GetMaterialLogQPMStatsResponse> {
  const queryParams = buildQueryParams(params as Record<string, unknown>)
  const res = await api.get(`/api/video-material-log/stat?${queryParams}`)
  return res.data
}

export async function getMaterialLogDetail(
  requestId: string
): Promise<GetMaterialLogDetailResponse> {
  const res = await api.get(
    `/api/video-material-log/${encodeURIComponent(requestId)}`,
    { skipBusinessError: true, skipErrorHandler: true }
  )
  return res.data
}

// ============================================================================
// Usage Statistics API
// ============================================================================

export interface UsageStatsUserOption {
  id: number
  username: string
  display_name: string
}

export async function getUsageStatsUserOptions(
  keyword: string
): Promise<UsageStatsUserOption[]> {
  const res = await api.get<{
    success: boolean
    data?: UsageStatsUserOption[]
    message?: string
  }>('/api/usage-stats/user-options', { params: { keyword } })
  if (!res.data.success) {
    throw new Error(res.data.message || 'Failed to load users')
  }
  return res.data.data ?? []
}

function usageStatsEndpoint(
  reportType: UsageStatsReportType,
  dataScope: UsageStatsDataScope
) {
  if (dataScope === 'all') return `/api/usage-stats/${reportType}`
  return `/api/usage-stats/${dataScope}/${reportType}`
}

export async function getUsageStats(
  reportType: UsageStatsReportType,
  params: UsageStatsParams,
  dataScope: UsageStatsDataScope
): Promise<GetUsageStatsResponse> {
  const queryParams = buildQueryParams(params as Record<string, unknown>)
  const res = await api.get(
    `${usageStatsEndpoint(reportType, dataScope)}?${queryParams}`,
    { skipBusinessError: true, skipErrorHandler: true }
  )
  return res.data
}

export async function rebuildUsageStats(params: {
  start_date: string
  end_date: string
}): Promise<{
  success: boolean
  message?: string
  data?: {
    count: number
    start_date: string
    end_date: string
    status: string
  }
}> {
  const res = await api.post('/api/usage-stats/rebuild', params, {
    skipBusinessError: true,
    skipErrorHandler: true,
  })
  return res.data
}

export function getUsageStatsExportUrl(
  reportType: UsageStatsReportType,
  params: UsageStatsParams,
  dataScope: UsageStatsDataScope
) {
  const queryParams = buildQueryParams(params as Record<string, unknown>)
  return `${usageStatsEndpoint(reportType, dataScope)}/export?${queryParams}`
}

export async function downloadUsageStatsCsv(
  reportType: UsageStatsReportType,
  params: UsageStatsParams,
  dataScope: UsageStatsDataScope
): Promise<void> {
  const res = await api.get(
    getUsageStatsExportUrl(reportType, params, dataScope),
    {
      responseType: 'blob',
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  const blob = res.data as Blob
  const contentType = getHeaderString(res.headers['content-type'])

  if (contentType.includes('application/json')) {
    const payload = JSON.parse(await blob.text()) as {
      success?: boolean
      message?: string
    }
    throw new Error(payload.message || '')
  }

  const url = URL.createObjectURL(blob)
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download =
    getDownloadFilename(getHeaderString(res.headers['content-disposition'])) ||
    `usage-statistics-${Date.now()}.csv`
  document.body.appendChild(anchor)
  anchor.click()
  anchor.remove()
  URL.revokeObjectURL(url)
}

function getHeaderString(value: unknown): string {
  return typeof value === 'string' ? value : ''
}

function getDownloadFilename(contentDisposition?: string): string {
  if (!contentDisposition) return ''
  const utf8Match = contentDisposition.match(/filename\*=UTF-8''([^;]+)/i)
  if (utf8Match?.[1]) {
    return decodeURIComponent(utf8Match[1].replaceAll('"', ''))
  }
  const match = contentDisposition.match(/filename="?([^";]+)"?/i)
  return match?.[1] || ''
}

export type { UsageChannelStatsRow, UsageSummaryStatsRow, UsageUserStatsRow }
