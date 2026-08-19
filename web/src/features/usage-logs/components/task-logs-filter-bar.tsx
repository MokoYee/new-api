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
import { useQueryClient, useIsFetching } from '@tanstack/react-query'
import { useNavigate, getRouteApi } from '@tanstack/react-router'
import type { Table } from '@tanstack/react-table'
import { useState, useEffect, useCallback, useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import { TASK_STATUS } from '../constants'
import { buildSearchParams } from '../lib/filter'
import { getDefaultTimeRange } from '../lib/utils'
import type {
  DrawingLogFilters,
  LogCategory,
  TaskLogFilters,
  TaskLogStatusFilter,
} from '../types'
import { CompactDateTimeRangePicker } from './compact-date-time-range-picker'
import { LogUsernameFilterCombobox } from './log-username-filter-combobox'
import {
  LogsFilterField,
  LogsFilterInput,
  LogsFilterToolbar,
} from './logs-filter-toolbar'
import { useLogsViewScope } from './usage-logs-provider'

const route = getRouteApi('/_authenticated/usage-logs/$section')
const ALL_STATUS_VALUE = 'all'

type TaskLikeLogCategory = Extract<LogCategory, 'drawing' | 'task'>
type TaskLogsFilters = DrawingLogFilters | TaskLogFilters

interface TaskLogsFilterBarProps<TData> {
  table: Table<TData>
  logCategory: TaskLikeLogCategory
}

function getFilterValue(
  filters: TaskLogsFilters,
  logCategory: TaskLikeLogCategory
): string {
  if (logCategory === 'drawing') {
    return (filters as DrawingLogFilters).mjId || ''
  }
  return (filters as TaskLogFilters).taskId || ''
}

function setFilterValue(
  filters: TaskLogsFilters,
  logCategory: TaskLikeLogCategory,
  value: string
): TaskLogsFilters {
  if (logCategory === 'drawing') {
    return { ...filters, mjId: value }
  }
  return { ...filters, taskId: value }
}

export function TaskLogsFilterBar<TData>(props: TaskLogsFilterBarProps<TData>) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const searchParams = route.useSearch()
  const { dataScope, showUserFields, showAdminFields } = useLogsViewScope()
  const fetchingLogs = useIsFetching({ queryKey: ['logs'] })

  const [filters, setFilters] = useState<TaskLogsFilters>(() => {
    const { start, end } = getDefaultTimeRange()
    return { startTime: start, endTime: end }
  })

  useEffect(() => {
    const { start, end } = getDefaultTimeRange()
    const baseFilters = {
      startTime: searchParams.startTime
        ? new Date(searchParams.startTime)
        : start,
      endTime: searchParams.endTime ? new Date(searchParams.endTime) : end,
      ...(showAdminFields && searchParams.channel
        ? { channel: String(searchParams.channel) }
        : {}),
    }
    const next: TaskLogsFilters =
      props.logCategory === 'drawing'
        ? {
            ...baseFilters,
            ...(searchParams.filter ? { mjId: searchParams.filter } : {}),
          }
        : {
            ...baseFilters,
            ...(searchParams.filter ? { taskId: searchParams.filter } : {}),
            ...(searchParams.requestId
              ? { requestId: searchParams.requestId }
              : {}),
            ...(showUserFields && searchParams.username
              ? { username: searchParams.username }
              : {}),
            ...(showUserFields && searchParams.status
              ? { status: searchParams.status }
              : {}),
          }

    setFilters(next)
  }, [
    props.logCategory,
    searchParams.startTime,
    searchParams.endTime,
    searchParams.channel,
    searchParams.filter,
    searchParams.requestId,
    searchParams.username,
    searchParams.status,
    showAdminFields,
    showUserFields,
  ])

  const handleChange = useCallback(
    (field: keyof TaskLogsFilters, value: Date | string | undefined) => {
      setFilters((prev) => ({ ...prev, [field]: value }))
    },
    []
  )

  const handleApply = useCallback(() => {
    const filterParams = buildSearchParams(
      {
        ...filters,
        channel: showAdminFields ? filters.channel : undefined,
        ...(props.logCategory === 'task'
          ? {
              username: showUserFields
                ? (filters as TaskLogFilters).username
                : undefined,
              status: showUserFields
                ? (filters as TaskLogFilters).status
                : undefined,
            }
          : {}),
      },
      props.logCategory
    )
    navigate({
      to: '/usage-logs/$section',
      params: { section: props.logCategory },
      search: {
        ...filterParams,
        page: 1,
      },
    })
    queryClient.invalidateQueries({ queryKey: ['logs'] })
  }, [
    filters,
    navigate,
    props.logCategory,
    queryClient,
    showAdminFields,
    showUserFields,
  ])

  const handleReset = useCallback(() => {
    const { start, end } = getDefaultTimeRange()
    const resetFilters: TaskLogsFilters = { startTime: start, endTime: end }
    setFilters(resetFilters)

    navigate({
      to: '/usage-logs/$section',
      params: { section: props.logCategory },
      search: {
        page: 1,
        startTime: start.getTime(),
        endTime: end.getTime(),
      },
    })
    queryClient.invalidateQueries({ queryKey: ['logs'] })
  }, [navigate, props.logCategory, queryClient])

  const handleKeyDown = useCallback(
    (e: React.KeyboardEvent) => {
      if (e.key === 'Enter') handleApply()
    },
    [handleApply]
  )

  const handleFilterChange = useCallback(
    (value: string) => {
      setFilters((prev) => setFilterValue(prev, props.logCategory, value))
    },
    [props.logCategory]
  )

  const filterValue = getFilterValue(filters, props.logCategory)
  const placeholder =
    props.logCategory === 'drawing'
      ? t('Filter by MjProxy task ID')
      : t('Filter by task ID')
  const requestId = (filters as TaskLogFilters).requestId || ''
  const username = (filters as TaskLogFilters).username || ''
  const status = (filters as TaskLogFilters).status
  const hasAdditionalFilters =
    !!filterValue ||
    !!requestId ||
    (showUserFields && (!!username || !!status)) ||
    (showAdminFields && !!filters.channel)
  const statusItems = useMemo(
    () => [
      { value: ALL_STATUS_VALUE, label: t('All Status') },
      { value: TASK_STATUS.SUCCESS, label: t('Success') },
      { value: TASK_STATUS.IN_PROGRESS, label: t('In Progress') },
      { value: TASK_STATUS.FAILURE, label: t('Failed') },
      { value: TASK_STATUS.NOT_START, label: t('Not Started') },
    ],
    [t]
  )
  const statusValue = status ?? ALL_STATUS_VALUE
  const statusLabel =
    statusItems.find((item) => item.value === statusValue)?.label ??
    t('All Status')
  const dateRangeFilter = (
    <LogsFilterField wide>
      <CompactDateTimeRangePicker
        start={filters.startTime}
        end={filters.endTime}
        onChange={({ start, end }) => {
          handleChange('startTime', start)
          handleChange('endTime', end)
        }}
      />
    </LogsFilterField>
  )
  const taskIdFilter = (
    <LogsFilterField>
      <LogsFilterInput
        aria-label={t('Task ID')}
        placeholder={placeholder}
        value={filterValue}
        onChange={(e) => handleFilterChange(e.target.value)}
        onKeyDown={handleKeyDown}
      />
    </LogsFilterField>
  )
  const requestIdFilter = props.logCategory === 'task' && (
    <LogsFilterField>
      <LogsFilterInput
        aria-label={t('Request ID')}
        placeholder={t('Filter by request ID')}
        value={requestId}
        onChange={(e) =>
          setFilters((prev) => ({ ...prev, requestId: e.target.value }))
        }
        onKeyDown={handleKeyDown}
      />
    </LogsFilterField>
  )
  const usernameFilter = props.logCategory === 'task' && showUserFields && (
    <LogsFilterField>
      <LogUsernameFilterCombobox
        dataScope={dataScope === 'managed' ? 'managed' : 'all'}
        value={username}
        onValueChange={(value) =>
          setFilters((prev) => ({ ...prev, username: value }))
        }
      />
    </LogsFilterField>
  )
  const channelFilter = showAdminFields ? (
    <LogsFilterField>
      <LogsFilterInput
        placeholder={t('Channel ID')}
        value={filters.channel || ''}
        onChange={(e) => handleChange('channel', e.target.value)}
        onKeyDown={handleKeyDown}
      />
    </LogsFilterField>
  ) : null
  const statusFilter = props.logCategory === 'task' && showUserFields && (
    <LogsFilterField>
      <Select
        items={statusItems}
        value={statusValue}
        onValueChange={(value) => {
          const nextStatus =
            value == null || value === ALL_STATUS_VALUE
              ? undefined
              : (value as TaskLogStatusFilter)
          setFilters((prev) => ({ ...prev, status: nextStatus }))
        }}
      >
        <SelectTrigger aria-label={t('Status')}>
          <SelectValue>{statusLabel}</SelectValue>
        </SelectTrigger>
        <SelectContent alignItemWithTrigger={false}>
          <SelectGroup>
            {statusItems.map((item) => (
              <SelectItem key={item.value} value={item.value}>
                {item.label}
              </SelectItem>
            ))}
          </SelectGroup>
        </SelectContent>
      </Select>
    </LogsFilterField>
  )

  return (
    <LogsFilterToolbar
      table={props.table}
      primaryFilters={
        <>
          {dateRangeFilter}
          {usernameFilter}
          {requestIdFilter}
          {taskIdFilter}
          {channelFilter}
          {statusFilter}
        </>
      }
      mobilePinnedFilters={dateRangeFilter}
      mobileFilters={
        <>
          {usernameFilter}
          {requestIdFilter}
          {taskIdFilter}
          {channelFilter}
          {statusFilter}
        </>
      }
      mobileFilterCount={
        [
          filterValue,
          requestId,
          showUserFields ? username : undefined,
          showAdminFields ? filters.channel : undefined,
          showUserFields ? status : undefined,
        ].filter(Boolean).length
      }
      hasActiveFilters={hasAdditionalFilters}
      onSearch={handleApply}
      searchLoading={fetchingLogs > 0}
      onReset={handleReset}
    />
  )
}
