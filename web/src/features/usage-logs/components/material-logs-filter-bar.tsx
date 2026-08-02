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
import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import { buildSearchParams } from '../lib/filter'
import { getDefaultTimeRange } from '../lib/utils'
import type {
  MaterialLogFilters,
  MaterialLogMode,
  MaterialLogOutcome,
} from '../types'
import { CompactDateTimeRangePicker } from './compact-date-time-range-picker'
import {
  LogsFilterField,
  LogsFilterInput,
  LogsFilterToolbar,
} from './logs-filter-toolbar'

const route = getRouteApi('/_authenticated/usage-logs/$section')
const ALL_FILTER_VALUE = 'all'

interface MaterialLogsFilterBarProps<TData> {
  table: Table<TData>
}

export function MaterialLogsFilterBar<TData>(
  props: MaterialLogsFilterBarProps<TData>
) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const searchParams = route.useSearch()
  const fetchingLogs = useIsFetching({ queryKey: ['logs', 'material'] })

  const [filters, setFilters] = useState<MaterialLogFilters>(() => {
    const { start, end } = getDefaultTimeRange()
    return { startTime: start, endTime: end }
  })

  useEffect(() => {
    const { start, end } = getDefaultTimeRange()
    setFilters({
      startTime: searchParams.startTime
        ? new Date(searchParams.startTime)
        : start,
      endTime: searchParams.endTime ? new Date(searchParams.endTime) : end,
      channel: searchParams.channel || undefined,
      requestId: searchParams.requestId || undefined,
      publicAssetId: searchParams.publicAssetId || undefined,
      username: searchParams.username || undefined,
      mode: searchParams.mode,
      outcome: searchParams.outcome,
    })
  }, [
    searchParams.startTime,
    searchParams.endTime,
    searchParams.channel,
    searchParams.requestId,
    searchParams.publicAssetId,
    searchParams.username,
    searchParams.mode,
    searchParams.outcome,
  ])

  const handleChange = useCallback(
    (field: keyof MaterialLogFilters, value: Date | string | undefined) => {
      setFilters((current) => ({ ...current, [field]: value }))
    },
    []
  )

  const handleApply = useCallback(() => {
    const filterParams = buildSearchParams(filters, 'material')
    const searchChanged =
      (searchParams.page ?? 1) !== 1 ||
      searchParams.startTime !== filterParams.startTime ||
      searchParams.endTime !== filterParams.endTime ||
      (searchParams.channel || undefined) !== filterParams.channel ||
      (searchParams.requestId || undefined) !== filterParams.requestId ||
      (searchParams.publicAssetId || undefined) !==
        filterParams.publicAssetId ||
      (searchParams.username || undefined) !== filterParams.username ||
      searchParams.mode !== filterParams.mode ||
      searchParams.outcome !== filterParams.outcome

    if (!searchChanged) {
      void queryClient.refetchQueries({
        queryKey: ['logs', 'material'],
        type: 'active',
      })
      return
    }

    navigate({
      to: '/usage-logs/$section',
      params: { section: 'material' },
      search: { ...filterParams, page: 1 },
    })
  }, [filters, navigate, queryClient, searchParams])

  const handleReset = useCallback(() => {
    const { start, end } = getDefaultTimeRange()
    setFilters({ startTime: start, endTime: end })
    navigate({
      to: '/usage-logs/$section',
      params: { section: 'material' },
      search: {
        page: 1,
        startTime: start.getTime(),
        endTime: end.getTime(),
      },
    })
  }, [navigate])

  const handleKeyDown = useCallback(
    (event: React.KeyboardEvent) => {
      if (event.key === 'Enter') handleApply()
    },
    [handleApply]
  )

  const modeItems = useMemo(
    () => [
      { value: ALL_FILTER_VALUE, label: t('All Modes') },
      { value: 'unified', label: t('Unified API') },
      { value: 'turbo_compatible', label: t('Turbo-compatible API') },
    ],
    [t]
  )
  const outcomeItems = useMemo(
    () => [
      { value: ALL_FILTER_VALUE, label: t('All Outcomes') },
      { value: 'success', label: t('Success') },
      { value: 'failure', label: t('Failed') },
    ],
    [t]
  )

  const modeValue = filters.mode ?? ALL_FILTER_VALUE
  const outcomeValue = filters.outcome ?? ALL_FILTER_VALUE
  const modeLabel =
    modeItems.find((item) => item.value === modeValue)?.label ?? t('All Modes')
  const outcomeLabel =
    outcomeItems.find((item) => item.value === outcomeValue)?.label ??
    t('All Outcomes')
  const hasActiveFilters = Boolean(
    filters.requestId ||
    filters.publicAssetId ||
    filters.username ||
    filters.channel ||
    filters.mode ||
    filters.outcome
  )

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
  const requestIdFilter = (
    <LogsFilterField>
      <LogsFilterInput
        placeholder={t('Request ID')}
        value={filters.requestId || ''}
        onChange={(event) => handleChange('requestId', event.target.value)}
        onKeyDown={handleKeyDown}
      />
    </LogsFilterField>
  )
  const assetIdFilter = (
    <LogsFilterField>
      <LogsFilterInput
        placeholder={t('Asset ID')}
        value={filters.publicAssetId || ''}
        onChange={(event) => handleChange('publicAssetId', event.target.value)}
        onKeyDown={handleKeyDown}
      />
    </LogsFilterField>
  )
  const usernameFilter = (
    <LogsFilterField>
      <LogsFilterInput
        placeholder={t('Username')}
        value={filters.username || ''}
        onChange={(event) => handleChange('username', event.target.value)}
        onKeyDown={handleKeyDown}
      />
    </LogsFilterField>
  )
  const channelFilter = (
    <LogsFilterField>
      <LogsFilterInput
        placeholder={t('Channel ID')}
        value={filters.channel || ''}
        onChange={(event) => handleChange('channel', event.target.value)}
        onKeyDown={handleKeyDown}
      />
    </LogsFilterField>
  )
  const modeFilter = (
    <LogsFilterField>
      <Select
        items={modeItems}
        value={modeValue}
        onValueChange={(value) =>
          handleChange(
            'mode',
            value == null || value === ALL_FILTER_VALUE
              ? undefined
              : (value as MaterialLogMode)
          )
        }
      >
        <SelectTrigger aria-label={t('Mode')}>
          <SelectValue>{modeLabel}</SelectValue>
        </SelectTrigger>
        <SelectContent alignItemWithTrigger={false}>
          <SelectGroup>
            {modeItems.map((item) => (
              <SelectItem key={item.value} value={item.value}>
                {item.label}
              </SelectItem>
            ))}
          </SelectGroup>
        </SelectContent>
      </Select>
    </LogsFilterField>
  )
  const outcomeFilter = (
    <LogsFilterField>
      <Select
        items={outcomeItems}
        value={outcomeValue}
        onValueChange={(value) =>
          handleChange(
            'outcome',
            value == null || value === ALL_FILTER_VALUE
              ? undefined
              : (value as MaterialLogOutcome)
          )
        }
      >
        <SelectTrigger aria-label={t('Outcome')}>
          <SelectValue>{outcomeLabel}</SelectValue>
        </SelectTrigger>
        <SelectContent alignItemWithTrigger={false}>
          <SelectGroup>
            {outcomeItems.map((item) => (
              <SelectItem key={item.value} value={item.value}>
                {item.label}
              </SelectItem>
            ))}
          </SelectGroup>
        </SelectContent>
      </Select>
    </LogsFilterField>
  )

  const allFilters = (
    <>
      {requestIdFilter}
      {assetIdFilter}
      {usernameFilter}
      {channelFilter}
      {modeFilter}
      {outcomeFilter}
    </>
  )

  return (
    <LogsFilterToolbar
      table={props.table}
      primaryFilters={
        <>
          {dateRangeFilter}
          {allFilters}
        </>
      }
      mobilePinnedFilters={dateRangeFilter}
      mobileFilters={allFilters}
      mobileFilterCount={
        [
          filters.requestId,
          filters.publicAssetId,
          filters.username,
          filters.channel,
          filters.mode,
          filters.outcome,
        ].filter(Boolean).length
      }
      hasActiveFilters={hasActiveFilters}
      onSearch={handleApply}
      searchLoading={fetchingLogs > 0}
      onReset={handleReset}
    />
  )
}
