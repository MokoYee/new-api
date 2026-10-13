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
import { useQuery } from '@tanstack/react-query'
import {
  type ColumnDef,
  type OnChangeFn,
  type SortingState,
  type VisibilityState,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import { Eye, EyeOff } from 'lucide-react'
import {
  useEffect,
  useMemo,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { DataTablePage } from '@/components/data-table'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import dayjs from '@/lib/dayjs'
import { formatLogQuota } from '@/lib/format'
import { cn } from '@/lib/utils'

import { getIntradayUsageStats } from '../intraday-api'
import type {
  IntradayUsageStatsParams,
  UsageStatsRow,
  UsageStatsSortBy,
  UsageStatsTotals,
} from '../types'
import { LogUsernameFilterCombobox } from './log-username-filter-combobox'
import {
  LogsFilterField,
  LogsFilterInput,
  LogsFilterToolbar,
} from './logs-filter-toolbar'
import { useUsageLogsContext } from './usage-logs-provider'

const defaultPagination = { pageIndex: 0, pageSize: 20 }
const defaultSorting: SortingState = [{ id: 'net_quota', desc: true }]
const defaultColumnVisibility: VisibilityState = {
  stat_date: false,
  billing_source: false,
}
const sortableColumnMap: Record<string, UsageStatsSortBy> = {
  request_count: 'request_count',
  tokens: 'total_tokens',
  cache_tokens: 'cache_tokens',
  net_quota: 'net_quota',
}
const emptyRows: UsageStatsRow[] = []

interface IntradayFilters {
  modelName: string
  username: string
  channelId: string
  userRemark: string
  tokenName: string
}

const defaultFilters: IntradayFilters = {
  modelName: '',
  username: '',
  channelId: '',
  userRemark: '',
  tokenName: '',
}

interface IntradayUsageStatisticsTableProps {
  columns: ColumnDef<UsageStatsRow>[]
  reportTypeFilter: ReactNode
}

export function IntradayUsageStatisticsTable(
  props: IntradayUsageStatisticsTableProps
) {
  const { t } = useTranslation()
  const { sensitiveVisible, setSensitiveVisible } = useUsageLogsContext()
  const [filters, setFilters] = useState<IntradayFilters>(defaultFilters)
  const [appliedFilters, setAppliedFilters] =
    useState<IntradayFilters>(defaultFilters)
  const [pagination, setPagination] = useState(defaultPagination)
  const [sorting, setSorting] = useState<SortingState>(defaultSorting)
  const [columnVisibility, setColumnVisibility] = useState<VisibilityState>(
    defaultColumnVisibility
  )

  const baseParams = useMemo<IntradayUsageStatsParams>(() => {
    const currentSort = sorting[0]
    const sortBy = currentSort ? sortableColumnMap[currentSort.id] : undefined
    let sortOrder: IntradayUsageStatsParams['sort_order']
    if (sortBy) {
      sortOrder = currentSort?.desc ? 'desc' : 'asc'
    }

    return {
      group_by: 'user',
      model_name: appliedFilters.modelName || undefined,
      token_name: appliedFilters.tokenName || undefined,
      username: appliedFilters.username || undefined,
      channel_id: toPositiveNumber(appliedFilters.channelId),
      user_remark: appliedFilters.userRemark || undefined,
      sort_by: sortBy,
      sort_order: sortOrder,
    }
  }, [appliedFilters, sorting])
  const params = useMemo<IntradayUsageStatsParams>(
    () => ({
      ...baseParams,
      p: pagination.pageIndex + 1,
      page_size: pagination.pageSize,
    }),
    [baseParams, pagination.pageIndex, pagination.pageSize]
  )

  const { data, isLoading, isFetching, refetch } = useQuery({
    queryKey: ['usage-statistics', 'intraday', params],
    queryFn: async () => {
      try {
        const result = await getIntradayUsageStats(params)
        if (!result?.success) {
          toast.error(result?.message || t('Failed to load usage statistics'))
        }
        return result
      } catch (error) {
        const message =
          error instanceof Error && error.message
            ? error.message
            : t('Failed to load usage statistics')
        toast.error(message)
        return {
          success: false,
          message,
          data: {
            items: [],
            stat_date: '',
            as_of: '',
            provisional: true,
            quota_per_unit: 0,
          },
        }
      }
    },
    placeholderData: (previousData) => previousData,
    refetchInterval: 60_000,
  })

  const loadFailed = data?.success === false
  const rows = useMemo(
    () =>
      (loadFailed
        ? emptyRows
        : data?.data?.items || emptyRows) as UsageStatsRow[],
    [data?.data?.items, loadFailed]
  )
  const totalRows = loadFailed ? 0 : data?.data?.total || 0
  const pageCount = Math.max(1, Math.ceil(totalRows / pagination.pageSize))

  const table = useReactTable({
    data: rows,
    columns: props.columns,
    defaultColumn: {
      enableSorting: false,
    },
    pageCount,
    rowCount: totalRows,
    state: {
      pagination,
      sorting,
      columnVisibility,
    },
    onPaginationChange: setPagination,
    onSortingChange: handleSortingChange,
    onColumnVisibilityChange: setColumnVisibility,
    autoResetPageIndex: false,
    getCoreRowModel: getCoreRowModel(),
    manualPagination: true,
    manualSorting: true,
    enableMultiSort: false,
  })
  const visibleColumnKey = table
    .getVisibleLeafColumns()
    .map((column) => column.id)
    .join('|')

  function handleSortingChange(
    updater: Parameters<OnChangeFn<SortingState>>[0]
  ) {
    setSorting((current) => {
      const next = typeof updater === 'function' ? updater(current) : updater
      const sortable = next.find((item) => sortableColumnMap[item.id])
      return sortable ? [sortable] : defaultSorting
    })
    setPagination((current) => ({ ...current, pageIndex: 0 }))
  }

  useEffect(() => {
    if (pagination.pageIndex <= pageCount - 1) return
    setPagination((current) =>
      current.pageIndex === 0 ? current : { ...current, pageIndex: 0 }
    )
  }, [pageCount, pagination.pageIndex])

  const handleApply = () => {
    const unchanged = intradayFiltersEqual(filters, appliedFilters)
    setPagination((current) => ({ ...current, pageIndex: 0 }))
    setAppliedFilters(filters)
    if (unchanged) {
      refetch().catch(() => undefined)
    }
  }
  const handleReset = () => {
    setFilters(defaultFilters)
    setAppliedFilters(defaultFilters)
    setPagination(defaultPagination)
    setSorting(defaultSorting)
    setColumnVisibility(defaultColumnVisibility)
  }
  const handleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Enter') handleApply()
  }

  const modelFilter = (
    <LogsFilterField>
      <LogsFilterInput
        placeholder={t('Model Name')}
        value={filters.modelName}
        onKeyDown={handleKeyDown}
        onChange={(event) =>
          setFilters((current) => ({
            ...current,
            modelName: event.target.value,
          }))
        }
      />
    </LogsFilterField>
  )
  const tokenNameFilter = (
    <LogsFilterField>
      <LogsFilterInput
        placeholder={t('Token Name')}
        value={filters.tokenName}
        onKeyDown={handleKeyDown}
        onChange={(event) =>
          setFilters((current) => ({
            ...current,
            tokenName: event.target.value,
          }))
        }
      />
    </LogsFilterField>
  )
  const usernameFilter = (
    <LogsFilterField>
      <LogUsernameFilterCombobox
        dataScope='analytics'
        value={filters.username}
        onValueChange={(value) =>
          setFilters((current) => ({ ...current, username: value || '' }))
        }
      />
    </LogsFilterField>
  )
  const channelFilter = (
    <LogsFilterField>
      <LogsFilterInput
        placeholder={t('Channel ID')}
        value={filters.channelId}
        onKeyDown={handleKeyDown}
        onChange={(event) =>
          setFilters((current) => ({
            ...current,
            channelId: event.target.value,
          }))
        }
      />
    </LogsFilterField>
  )
  const userRemarkFilter = (
    <LogsFilterField>
      <LogsFilterInput
        placeholder={t('User Remark')}
        value={filters.userRemark}
        onKeyDown={handleKeyDown}
        onChange={(event) =>
          setFilters((current) => ({
            ...current,
            userRemark: event.target.value,
          }))
        }
      />
    </LogsFilterField>
  )
  const reportFilters = (
    <>
      {usernameFilter}
      {channelFilter}
      {tokenNameFilter}
      {modelFilter}
    </>
  )
  const currentSort = sorting[0]
  const defaultSort = defaultSorting[0]
  const hasCustomSorting =
    sorting.length !== defaultSorting.length ||
    currentSort?.id !== defaultSort?.id ||
    currentSort?.desc !== defaultSort?.desc
  const hasActiveFilters =
    !intradayFiltersEqual(filters, defaultFilters) || hasCustomSorting
  const advancedFilterCount = Number(filters.userRemark !== '')
  const statsBar = (
    <div className='flex flex-wrap items-center gap-1.5'>
      {data?.data?.stat_date && (
        <StatusBadge
          label={`${t('Today')} ${data.data.stat_date}`}
          variant='neutral'
          copyable={false}
        />
      )}
      {data?.data?.as_of && (
        <StatusBadge
          label={`${t('Updated')} ${formatIntradayAsOf(data.data.as_of)}`}
          variant='neutral'
          copyable={false}
        />
      )}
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
      <IntradayTotalsBadges
        totals={loadFailed ? undefined : data?.data?.totals}
        loading={isFetching}
        visible={sensitiveVisible}
      />
    </div>
  )

  return (
    <div className='flex h-full min-h-0 flex-col gap-3'>
      <LogsFilterToolbar
        table={table}
        compactPrimaryFilters
        viewOptionsKey='intraday:user:all'
        primaryFilters={
          <>
            {props.reportTypeFilter}
            <div className='grid min-w-0 flex-1 grid-cols-1 gap-2 sm:grid-cols-[repeat(auto-fit,minmax(10rem,1fr))]'>
              {reportFilters}
              {userRemarkFilter}
            </div>
          </>
        }
        mobilePinnedFilters={props.reportTypeFilter}
        mobileFilters={
          <>
            {reportFilters}
            {userRemarkFilter}
          </>
        }
        stats={statsBar}
        hasActiveFilters={hasActiveFilters}
        mobileFilterCount={
          Number(filters.modelName !== '') +
          Number(filters.tokenName !== '') +
          Number(filters.username !== '') +
          Number(filters.channelId !== '') +
          advancedFilterCount
        }
        onReset={handleReset}
        onSearch={handleApply}
        searchLoading={isFetching}
      />

      <DataTablePage
        key={`intraday:user:${visibleColumnKey}`}
        table={table}
        columns={props.columns}
        isLoading={isLoading}
        isFetching={isFetching}
        emptyTitle={
          loadFailed
            ? t('Failed to load usage statistics')
            : t('No Usage Statistics Found')
        }
        emptyDescription={
          loadFailed
            ? data?.message || t('Please try again later.')
            : t('No data')
        }
        skeletonKeyPrefix='intraday-usage-statistics-skeleton'
        tableClassName={cn(
          '[&_[data-slot=table]]:text-[13px] [&_[data-slot=table]_td]:text-[13px] [&_[data-slot=table]_td_*]:text-[13px] [&_[data-slot=table]_th]:text-[13px] [&_[data-slot=table]_th_*]:text-[13px]'
        )}
        tableHeaderClassName='bg-muted/30 sticky top-0 z-10'
        toolbar={null}
        className='min-h-0 flex-1'
        applyHeaderSize
      />
    </div>
  )
}

function IntradayTotalsBadges(props: {
  totals?: UsageStatsTotals
  loading: boolean
  visible: boolean
}) {
  const { t } = useTranslation()
  const cacheWrite5m = props.totals?.cache_write_5m_tokens || 0
  const cacheWrite1h = props.totals?.cache_write_1h_tokens || 0
  const cacheWrite =
    cacheWrite5m > 0 || cacheWrite1h > 0
      ? cacheWrite5m + cacheWrite1h
      : props.totals?.cache_write_tokens || 0
  const cacheTokens = (props.totals?.cache_read_tokens || 0) + cacheWrite

  return (
    <>
      <IntradayTotalBadge
        label={t('Usage')}
        value={formatBadgeValue(
          props.loading,
          props.visible,
          formatLogQuota(props.totals?.net_quota || 0)
        )}
        accent='bg-sky-500/70'
      />
      <IntradayTotalBadge
        label={t('Count')}
        value={formatBadgeValue(
          props.loading,
          props.visible,
          formatCompactNumber(props.totals?.request_count || 0)
        )}
        accent='bg-rose-500/65'
      />
      <IntradayTotalBadge
        label={t('Main Tokens')}
        value={formatBadgeValue(
          props.loading,
          props.visible,
          formatCompactNumber(props.totals?.total_tokens || 0)
        )}
        accent='bg-slate-400/70'
      />
      <IntradayTotalBadge
        label={t('Cache')}
        value={formatBadgeValue(
          props.loading,
          props.visible,
          formatCompactNumber(cacheTokens)
        )}
        accent='bg-amber-500/70'
      />
    </>
  )
}

function IntradayTotalBadge(props: {
  label: string
  value: string
  accent: string
}) {
  return (
    <span className='border-border/60 bg-muted/25 inline-flex h-7 items-center gap-2 rounded-md border px-2.5 text-xs shadow-xs'>
      <span className={cn('h-3.5 w-0.5 rounded-full', props.accent)} />
      <span className='text-muted-foreground'>{props.label}</span>
      <span className='text-foreground/85 font-mono font-semibold tabular-nums'>
        {props.value}
      </span>
    </span>
  )
}

function formatBadgeValue(loading: boolean, visible: boolean, value: string) {
  if (loading) return '...'
  return visible ? value : '••••'
}

function formatCompactNumber(value: number) {
  const absolute = Math.abs(value)
  const units = ['', 'K', 'M', 'B', 'T', 'P']
  let scaled = absolute
  let unitIndex = 0

  while (scaled >= 1000 && unitIndex < units.length - 1) {
    scaled /= 1000
    unitIndex += 1
  }

  const sign = value < 0 ? '-' : ''
  if (unitIndex === 0) return `${sign}${Math.round(scaled).toLocaleString()}`
  return `${sign}${scaled.toFixed(2)}${units[unitIndex]}`
}

function formatIntradayAsOf(value: string | number) {
  if (typeof value === 'number') {
    if (value === 0) return '-'
    const milliseconds = value >= 1_000_000_000_000 ? value : value * 1000
    return dayjs(milliseconds).format('HH:mm')
  }

  const normalized = value.trim()
  if (!normalized) return '-'
  if (/^\d+$/.test(normalized)) {
    const timestamp = Number(normalized)
    if (Number.isSafeInteger(timestamp)) {
      if (timestamp === 0) return '-'
      const milliseconds =
        timestamp >= 1_000_000_000_000 ? timestamp : timestamp * 1000
      return dayjs(milliseconds).format('HH:mm')
    }
  }

  const date = new Date(normalized)
  return Number.isNaN(date.getTime()) ? normalized : dayjs(date).format('HH:mm')
}

function intradayFiltersEqual(left: IntradayFilters, right: IntradayFilters) {
  return (
    left.modelName === right.modelName &&
    left.username === right.username &&
    left.channelId === right.channelId &&
    left.userRemark === right.userRemark &&
    left.tokenName === right.tokenName
  )
}

function toPositiveNumber(value: string): number | undefined {
  const number = Number(value)
  return Number.isInteger(number) && number > 0 ? number : undefined
}
