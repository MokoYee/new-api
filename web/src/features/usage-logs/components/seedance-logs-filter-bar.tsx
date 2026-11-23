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
import { useIsFetching, useQueryClient } from '@tanstack/react-query'
import { getRouteApi, useNavigate } from '@tanstack/react-router'
import type { Table } from '@tanstack/react-table'
import { Eye, EyeOff } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import { TASK_STATUS } from '../constants'
import {
  buildSeedanceLogSearchKey,
  getDefaultSeedanceTimeRange,
} from '../lib/utils'
import type { SeedanceTaskSummary, TaskLogStatusFilter } from '../types'
import { CompactDateTimeRangePicker } from './compact-date-time-range-picker'
import { LogModelFilterCombobox } from './log-model-filter-combobox'
import { LogUsernameFilterCombobox } from './log-username-filter-combobox'
import {
  LogsFilterField,
  LogsFilterInput,
  LogsFilterToolbar,
} from './logs-filter-toolbar'
import { SeedanceLogsStats } from './seedance-logs-stats'
import { useLogsViewScope, useUsageLogsContext } from './usage-logs-provider'

const route = getRouteApi('/_authenticated/usage-logs/$section')
const ALL_STATUS_VALUE = 'all'

type SeedanceFilters = {
  startTime: Date
  endTime: Date
  model?: string
  group?: string
  token?: string
  requestId?: string
  username?: string
  taskId?: string
  upstreamTaskId?: string
  channel?: string
  status?: TaskLogStatusFilter
  type?: 'seedance' | 'wan' | 'minimax'
}

export function SeedanceLogsFilterBar<TData>(props: {
  table: Table<TData>
  summary?: SeedanceTaskSummary
}) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const routeParams = route.useParams()
  const searchParams = route.useSearch()
  const { dataScope, showUserFields, showAdminFields } = useLogsViewScope()
  const {
    sensitiveVisible,
    seedanceInternalDetailsVisible,
    setSeedanceInternalDetailsVisible,
  } = useUsageLogsContext()
  const fetchingLogs = useIsFetching({ queryKey: ['logs', 'video'] })
  const defaultRange = useMemo(() => getDefaultSeedanceTimeRange(), [])
  const [filters, setFilters] = useState<SeedanceFilters>(() => ({
    startTime: searchParams.startTime
      ? new Date(searchParams.startTime)
      : defaultRange.start,
    endTime: searchParams.endTime
      ? new Date(searchParams.endTime)
      : defaultRange.end,
    model: searchParams.model || undefined,
    group: searchParams.group || undefined,
    token: searchParams.token || undefined,
    requestId: searchParams.requestId || undefined,
    username: searchParams.username || undefined,
    taskId: searchParams.filter || undefined,
    upstreamTaskId: searchParams.upstreamTaskId || undefined,
    channel: searchParams.channel || undefined,
    status: searchParams.status,
    type: searchParams.videoType as SeedanceFilters['type'],
  }))
  const statusItems = useMemo(
    () => [
      { value: ALL_STATUS_VALUE, label: t('All Status') },
      { value: TASK_STATUS.SUCCESS, label: t('Success') },
      { value: TASK_STATUS.IN_PROGRESS, label: t('In Progress') },
      { value: TASK_STATUS.QUEUED, label: t('Queued') },
      { value: TASK_STATUS.FAILURE, label: t('Failed') },
    ],
    [t]
  )
  const videoTypeItems = useMemo(
    () => [
      { value: 'all', label: t('All Video Types') },
      { value: 'seedance', label: t('Seedance') },
      { value: 'wan', label: t('Wan') },
      { value: 'minimax', label: t('MiniMax') },
    ],
    [t]
  )
  const videoTypeValue = filters.type ?? 'all'
  const statusValue = filters.status ?? ALL_STATUS_VALUE
  const statusLabel =
    statusItems.find((item) => item.value === statusValue)?.label ??
    t('All Status')
  const inputType = sensitiveVisible ? 'text' : 'password'

  const apply = () => {
    const nextSearch = {
      page: 1,
      pageSize: searchParams.pageSize,
      startTime: filters.startTime.getTime(),
      endTime: filters.endTime.getTime(),
      model: filters.model,
      group: filters.group,
      token: filters.token,
      requestId: filters.requestId,
      username: showUserFields ? filters.username : undefined,
      filter: filters.taskId,
      upstreamTaskId: showAdminFields
        ? filters.upstreamTaskId?.trim() || undefined
        : undefined,
      channel: showAdminFields ? filters.channel : undefined,
      status: filters.status,
      videoType: filters.type,
    }
    if (
      buildSeedanceLogSearchKey(nextSearch) ===
      buildSeedanceLogSearchKey(searchParams)
    ) {
      void queryClient.invalidateQueries({
        queryKey: ['logs', 'video', dataScope],
      })
      return
    }
    void navigate({
      to: '/usage-logs/$section',
      params: { section: routeParams.section },
      search: nextSearch,
    })
  }
  const reset = () => {
    const range = getDefaultSeedanceTimeRange()
    const next = { startTime: range.start, endTime: range.end }
    setFilters(next)
    const nextSearch = {
      page: 1,
      pageSize: searchParams.pageSize,
      startTime: range.start.getTime(),
      endTime: range.end.getTime(),
    }
    if (
      buildSeedanceLogSearchKey(nextSearch) ===
      buildSeedanceLogSearchKey(searchParams)
    ) {
      void queryClient.invalidateQueries({
        queryKey: ['logs', 'video', dataScope],
      })
      return
    }
    void navigate({
      to: '/usage-logs/$section',
      params: { section: routeParams.section },
      search: nextSearch,
    })
  }
  const onKeyDown = (event: React.KeyboardEvent) => {
    if (event.key === 'Enter') apply()
  }
  const change = (
    field: keyof SeedanceFilters,
    value: Date | string | undefined
  ) => {
    setFilters((current) => ({ ...current, [field]: value }))
  }
  const dateFilter = (
    <LogsFilterField wide>
      <CompactDateTimeRangePicker
        start={filters.startTime}
        end={filters.endTime}
        onChange={({ start, end }) =>
          setFilters((current) => ({
            ...current,
            startTime: start ?? current.startTime,
            endTime: end ?? current.endTime,
          }))
        }
      />
    </LogsFilterField>
  )
  const statusFilter = (
    <LogsFilterField>
      <Select
        items={statusItems}
        value={statusValue}
        onValueChange={(value) =>
          change(
            'status',
            value == null || value === ALL_STATUS_VALUE
              ? undefined
              : (value as TaskLogStatusFilter)
          )
        }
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
  const videoTypeFilter = (
    <LogsFilterField>
      <Select
        items={videoTypeItems}
        value={videoTypeValue}
        onValueChange={(value) =>
          change(
            'type',
            value == null || value === 'all'
              ? undefined
              : (value as SeedanceFilters['type'])
          )
        }
      >
        <SelectTrigger aria-label={t('Video Type')}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent alignItemWithTrigger={false}>
          <SelectGroup>
            {videoTypeItems.map((item) => (
              <SelectItem key={item.value} value={item.value}>
                {item.label}
              </SelectItem>
            ))}
          </SelectGroup>
        </SelectContent>
      </Select>
    </LogsFilterField>
  )
  const fields = (
    <>
      <LogsFilterField>
        <LogModelFilterCombobox
          value={filters.model}
          onValueChange={(value) => change('model', value)}
        />
      </LogsFilterField>
      <LogsFilterField>
        <LogsFilterInput
          placeholder={t('Filter by task ID')}
          value={filters.taskId || ''}
          onChange={(event) => change('taskId', event.target.value)}
          onKeyDown={onKeyDown}
        />
      </LogsFilterField>
      <LogsFilterField>
        <LogsFilterInput
          placeholder={t('Group')}
          type={inputType}
          value={filters.group || ''}
          onChange={(event) => change('group', event.target.value)}
          onKeyDown={onKeyDown}
        />
      </LogsFilterField>
      {statusFilter}
    </>
  )
  const advanced = (
    <>
      <LogsFilterField>
        <LogsFilterInput
          placeholder={t('Token Name')}
          type={inputType}
          value={filters.token || ''}
          onChange={(event) => change('token', event.target.value)}
          onKeyDown={onKeyDown}
        />
      </LogsFilterField>
      <LogsFilterField>
        <LogsFilterInput
          aria-label={t('Request ID')}
          placeholder={t('Request ID')}
          value={filters.requestId || ''}
          onChange={(event) => change('requestId', event.target.value)}
          onKeyDown={onKeyDown}
        />
      </LogsFilterField>
      {showUserFields && (
        <LogsFilterField>
          <LogUsernameFilterCombobox
            dataScope={dataScope === 'managed' ? 'managed' : 'all'}
            value={filters.username || ''}
            onValueChange={(value) => change('username', value)}
          />
        </LogsFilterField>
      )}
      {showAdminFields && (
        <LogsFilterField>
          <LogsFilterInput
            placeholder={t('Channel ID')}
            value={filters.channel || ''}
            onChange={(event) => change('channel', event.target.value)}
            onKeyDown={onKeyDown}
          />
        </LogsFilterField>
      )}
      {showAdminFields && (
        <LogsFilterField>
          <LogsFilterInput
            aria-label={t('Upstream Task ID')}
            placeholder={t('Upstream Task ID')}
            value={filters.upstreamTaskId || ''}
            onChange={(event) => change('upstreamTaskId', event.target.value)}
            onKeyDown={onKeyDown}
          />
        </LogsFilterField>
      )}
      {videoTypeFilter}
    </>
  )
  const activeFilters = [
    filters.model,
    filters.group,
    filters.taskId,
    filters.status,
    filters.type,
    filters.token,
    filters.requestId,
    showUserFields ? filters.username : undefined,
    showAdminFields ? filters.channel : undefined,
    showAdminFields ? filters.upstreamTaskId : undefined,
  ].filter(Boolean).length
  const internalDetailsToggle = (
    <Button
      variant='ghost'
      size='icon'
      onClick={() =>
        setSeedanceInternalDetailsVisible(!seedanceInternalDetailsVisible)
      }
      aria-label={seedanceInternalDetailsVisible ? t('Hide') : t('Show')}
      className='text-muted-foreground hover:text-foreground size-7'
    >
      {seedanceInternalDetailsVisible ? <Eye /> : <EyeOff />}
    </Button>
  )

  return (
    <LogsFilterToolbar
      table={props.table}
      primaryFilters={
        <>
          {dateFilter}
          {fields}
        </>
      }
      advancedFilters={advanced}
      mobilePinnedFilters={dateFilter}
      mobileFilters={
        <>
          {fields}
          {advanced}
        </>
      }
      stats={<SeedanceLogsStats summary={props.summary} />}
      actionStart={showAdminFields ? internalDetailsToggle : undefined}
      mobileFilterCount={activeFilters}
      advancedFilterCount={
        [
          filters.token,
          filters.requestId,
          filters.type,
          showUserFields ? filters.username : undefined,
          showAdminFields ? filters.channel : undefined,
          showAdminFields ? filters.upstreamTaskId : undefined,
        ].filter(Boolean).length
      }
      hasAdvancedActiveFilters={Boolean(
        filters.token ||
        filters.requestId ||
        filters.type ||
        (showUserFields && filters.username) ||
        (showAdminFields && (filters.channel || filters.upstreamTaskId))
      )}
      hasActiveFilters={activeFilters > 0}
      onReset={reset}
      onSearch={apply}
      searchLoading={fetchingLogs > 0}
      viewOptionsKey={`seedance-${dataScope}`}
      useLeafColumnOrder
    />
  )
}
