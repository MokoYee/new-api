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
import { useCallback, useEffect, useMemo, useState } from 'react'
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
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'

import { buildSearchParams } from '../lib/filter'
import { getDefaultTimeRange } from '../lib/utils'
import type { MaterialLogFilters, MaterialLogOutcome } from '../types'
import { CompactDateTimeRangePicker } from './compact-date-time-range-picker'
import { LogUsernameFilterCombobox } from './log-username-filter-combobox'
import {
  LogsFilterField,
  LogsFilterInput,
  LogsFilterToolbar,
} from './logs-filter-toolbar'
import { MaterialLogsStats } from './material-logs-stats'
import { useUsageLogsContext } from './usage-logs-provider'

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
  const { sensitiveVisible, setSensitiveVisible } = useUsageLogsContext()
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
      outcome: searchParams.outcome,
    })
  }, [
    searchParams.startTime,
    searchParams.endTime,
    searchParams.channel,
    searchParams.requestId,
    searchParams.publicAssetId,
    searchParams.username,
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
      searchParams.outcome !== filterParams.outcome

    if (!searchChanged) {
      void queryClient.refetchQueries({
        queryKey: ['logs', 'material'],
        type: 'active',
      })
      void queryClient.refetchQueries({
        queryKey: ['usage-logs-material-qpm'],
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

  const outcomeItems = useMemo(
    () => [
      { value: ALL_FILTER_VALUE, label: t('All') },
      { value: 'success', label: t('Success') },
      { value: 'failure', label: t('Failed') },
    ],
    [t]
  )

  const outcomeValue = filters.outcome ?? ALL_FILTER_VALUE
  const outcomeLabel =
    outcomeItems.find((item) => item.value === outcomeValue)?.label ?? t('All')
  const hasActiveFilters = Boolean(
    filters.requestId ||
    filters.publicAssetId ||
    filters.username ||
    filters.channel ||
    filters.outcome
  )
  const sensitiveToggle = (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            variant='ghost'
            size='icon'
            onClick={() => setSensitiveVisible(!sensitiveVisible)}
            aria-label={sensitiveVisible ? t('Hide') : t('Show')}
            className='text-muted-foreground hover:text-foreground size-7'
          />
        }
      >
        {sensitiveVisible ? <Eye /> : <EyeOff />}
      </TooltipTrigger>
      <TooltipContent>
        {sensitiveVisible ? t('Hide') : t('Show')}
      </TooltipContent>
    </Tooltip>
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
      <LogUsernameFilterCombobox
        dataScope='all'
        value={filters.username || ''}
        onValueChange={(value) => handleChange('username', value)}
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
      {channelFilter}
      {requestIdFilter}
      {assetIdFilter}
      {usernameFilter}
      {outcomeFilter}
    </>
  )

  return (
    <LogsFilterToolbar
      table={props.table}
      stats={<MaterialLogsStats />}
      actionStart={sensitiveToggle}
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
