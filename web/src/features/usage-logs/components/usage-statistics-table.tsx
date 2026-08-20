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
import type { TFunction } from 'i18next'
import {
  ChevronDown,
  Download,
  Eye,
  EyeOff,
  HelpCircle,
  KeyRound,
} from 'lucide-react'
import {
  useEffect,
  useMemo,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { DataTableColumnHeader, DataTablePage } from '@/components/data-table'
import { StatusBadge } from '@/components/status-badge'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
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
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { useIsAdmin } from '@/hooks/use-admin'
import { getUserAvatarFallback, getUserAvatarStyle } from '@/lib/avatar'
import { formatLogQuota } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import {
  downloadUsageStatsCsv,
  getUsageStats,
  rebuildUsageStats,
  repriceUsageStats,
} from '../api'
import {
  getUsageStatsReportConfig,
  type UsageStatsReportConfig,
} from '../lib/usage-stats-report-config'
import type {
  UsageStatsGroupBy,
  UsageStatsBaseRow,
  UsageStatsDataScope,
  UsageStatsParams,
  UsageProfitStatsRow,
  UsageStatsReportType,
  UsageStatsRow,
  UsageStatsSortBy,
  UsageStatsSortOrder,
  UsageStatsTotals,
  UsageProfitTotals,
} from '../types'
import { IntradayUsageStatisticsTable } from './intraday-usage-statistics-table'
import { LogUsernameFilterCombobox } from './log-username-filter-combobox'
import {
  LogsFilterField,
  LogsFilterInput,
  LogsFilterToolbar,
} from './logs-filter-toolbar'
import { ModelBadge } from './model-badge'
import { useUsageLogsContext } from './usage-logs-provider'
import { UsageStatsDateRangePicker } from './usage-stats-date-range-picker'

type UsageStatsViewType = UsageStatsReportType | 'intraday'
type AgentSummaryDimension = 'user' | 'date'

const reportTypes: UsageStatsViewType[] = [
  'intraday',
  'summary',
  'user',
  'channel',
  'profit',
]
const usageStatsGroupByDetail: UsageStatsGroupBy = 'detail'
const emptyUsageStatsRows: UsageStatsRow[] = []
const defaultUsageStatsPagination = { pageIndex: 0, pageSize: 20 }
const defaultUsageStatsColumnVisibility: VisibilityState = {
  billing_source: false,
  cost_base_quota: false,
}
const usageStatsSortableColumnMap: Record<string, UsageStatsSortBy> = {
  stat_date: 'date',
  request_count: 'request_count',
  tokens: 'total_tokens',
  cache_tokens: 'cache_tokens',
  net_quota: 'net_quota',
  cost_quota: 'cost_quota',
  gross_profit_quota: 'gross_profit_quota',
  profit_rate: 'profit_rate',
}

interface UsageStatsFilters {
  startTime?: Date
  endTime?: Date
  modelName: string
  channelId: string
  username: string
  userRemark: string
  tokenName: string
}

function getDefaultUsageStatsFilters(): UsageStatsFilters {
  const now = new Date()
  const yesterday = new Date(now)
  yesterday.setDate(now.getDate() - 1)
  yesterday.setHours(23, 59, 59, 999)

  const start = new Date(yesterday)
  start.setDate(yesterday.getDate() - 29)
  start.setHours(0, 0, 0, 0)

  return {
    startTime: start,
    endTime: yesterday,
    modelName: '',
    channelId: '',
    username: '',
    userRemark: '',
    tokenName: '',
  }
}

function getUsageStatsDataScope(
  isAgent: boolean,
  canViewAll: boolean
): UsageStatsDataScope {
  if (isAgent) return 'managed'
  if (canViewAll) return 'all'
  return 'self'
}

function getAgentEffectiveReportType(
  viewType: UsageStatsViewType,
  summaryDimension: AgentSummaryDimension
): UsageStatsReportType {
  if (viewType === 'intraday') return 'summary'
  if (viewType !== 'summary') return viewType
  return summaryDimension === 'user' ? 'user' : 'summary'
}

function getAgentEffectiveGroupBy(
  viewType: UsageStatsViewType,
  summaryDimension: AgentSummaryDimension
): UsageStatsGroupBy {
  if (viewType !== 'summary') return usageStatsGroupByDetail
  return summaryDimension
}

function getAgentDefaultGroupBy(
  viewType: UsageStatsViewType
): UsageStatsGroupBy {
  return viewType === 'summary' ? 'user' : usageStatsGroupByDetail
}

export function UsageStatisticsTable() {
  const { t } = useTranslation()
  const isAdmin = useIsAdmin()
  const role = useAuthStore((state) => state.auth.user?.role ?? ROLE.GUEST)
  const isAgent = role === ROLE.AGENT
  const hasAnalyticsScope = useAuthStore(
    (state) => state.auth.user?.permissions?.analytics_scope === true
  )
  const canViewAllUsageStatistics = !isAgent && (isAdmin || hasAnalyticsScope)
  const statsDataScope = getUsageStatsDataScope(
    isAgent,
    canViewAllUsageStatistics
  )
  const { sensitiveVisible, setSensitiveVisible } = useUsageLogsContext()
  const [defaultFilters] = useState<UsageStatsFilters>(() =>
    getDefaultUsageStatsFilters()
  )
  const [reportType, setReportType] = useState<UsageStatsViewType>(() =>
    canViewAllUsageStatistics ? 'intraday' : 'summary'
  )
  const [groupBy, setGroupBy] = useState<UsageStatsGroupBy>(
    usageStatsGroupByDetail
  )
  const [summaryDimension, setSummaryDimension] =
    useState<AgentSummaryDimension>('user')
  const [filters, setFilters] = useState<UsageStatsFilters>(defaultFilters)
  const [appliedFilters, setAppliedFilters] =
    useState<UsageStatsFilters>(defaultFilters)
  const [pagination, setPagination] = useState(defaultUsageStatsPagination)
  const [columnVisibility, setColumnVisibility] = useState<VisibilityState>(
    defaultUsageStatsColumnVisibility
  )
  const [sorting, setSorting] = useState<SortingState>(() =>
    getDefaultUsageStatsSorting(
      isAgent ? 'user' : 'summary',
      isAgent ? 'user' : usageStatsGroupByDetail,
      canViewAllUsageStatistics || isAgent
    )
  )
  const [exporting, setExporting] = useState(false)
  const [repriceOpen, setRepriceOpen] = useState(false)
  const [repricing, setRepricing] = useState(false)
  const [rebuildOpen, setRebuildOpen] = useState(false)
  const [rebuilding, setRebuilding] = useState(false)

  const effectiveViewType =
    reportType === 'intraday' && !canViewAllUsageStatistics
      ? 'summary'
      : reportType
  const isIntraday = effectiveViewType === 'intraday'
  const effectiveReportType = isAgent
    ? getAgentEffectiveReportType(effectiveViewType, summaryDimension)
    : getEffectiveUsageStatsReportType(
        effectiveViewType,
        canViewAllUsageStatistics
      )
  const effectiveGroupBy = isAgent
    ? getAgentEffectiveGroupBy(effectiveViewType, summaryDimension)
    : getEffectiveUsageStatsGroupBy(
        effectiveReportType,
        groupBy,
        canViewAllUsageStatistics
      )
  const reportConfig = useMemo(
    () =>
      getUsageStatsReportConfig(
        effectiveReportType,
        canViewAllUsageStatistics,
        effectiveGroupBy,
        isAgent
      ),
    [canViewAllUsageStatistics, effectiveGroupBy, effectiveReportType, isAgent]
  )
  const canUseGroupBy =
    canViewAllUsageStatistics &&
    (effectiveReportType === 'user' ||
      effectiveReportType === 'channel' ||
      effectiveReportType === 'profit')

  const baseParams = useMemo(
    () =>
      buildUsageStatsParams(
        appliedFilters,
        reportConfig,
        canUseGroupBy || (isAgent && effectiveReportType === 'user')
          ? effectiveGroupBy
          : undefined,
        sorting
      ),
    [
      appliedFilters,
      canUseGroupBy,
      effectiveGroupBy,
      effectiveReportType,
      isAgent,
      reportConfig,
      sorting,
    ]
  )
  const params = useMemo(
    () => ({
      ...baseParams,
      p: pagination.pageIndex + 1,
      page_size: pagination.pageSize,
    }),
    [baseParams, pagination.pageIndex, pagination.pageSize]
  )
  const rebuildDateRange = useMemo(
    () => ({
      start_date: formatUsageStatsDate(filters.startTime),
      end_date: formatUsageStatsDate(filters.endTime),
    }),
    [filters.endTime, filters.startTime]
  )

  const { data, isLoading, isFetching, refetch } = useQuery({
    queryKey: [
      'usage-statistics',
      effectiveReportType,
      effectiveGroupBy,
      params,
      statsDataScope,
      summaryDimension,
    ],
    queryFn: async () => {
      try {
        const result = await getUsageStats(
          effectiveReportType,
          params,
          statsDataScope
        )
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
            latest_date: '',
            start_date: baseParams.start_date || '',
            end_date: baseParams.end_date || '',
            quota_per_unit: 0,
          },
        }
      }
    },
    enabled: !isIntraday,
    placeholderData: (previousData, previousQuery) => {
      if (
        previousQuery?.queryKey[1] === effectiveReportType &&
        previousQuery?.queryKey[2] === effectiveGroupBy &&
        previousQuery?.queryKey[4] === statsDataScope &&
        previousQuery?.queryKey[5] === summaryDimension
      ) {
        return previousData
      }
      return undefined
    },
  })

  const loadFailed = data?.success === false
  const rows = useMemo(
    () =>
      (loadFailed
        ? emptyUsageStatsRows
        : data?.data?.items || emptyUsageStatsRows) as UsageStatsRow[],
    [data?.data?.items, loadFailed]
  )
  const columns = useUsageStatisticsColumns(
    effectiveReportType,
    effectiveGroupBy,
    canViewAllUsageStatistics,
    isAdmin,
    isAgent
  )
  const intradayColumns = useUsageStatisticsColumns(
    'user',
    'user',
    canViewAllUsageStatistics,
    isAdmin,
    false
  )
  const totalRows = loadFailed ? 0 : data?.data?.total || 0
  const pageCount = Math.max(1, Math.ceil(totalRows / pagination.pageSize))

  const table = useReactTable({
    data: rows,
    columns: columns as ColumnDef<UsageStatsRow>[],
    defaultColumn: {
      enableSorting: false,
    },
    pageCount,
    rowCount: totalRows,
    state: {
      pagination,
      columnVisibility,
      sorting,
    },
    onPaginationChange: setPagination,
    onColumnVisibilityChange: setColumnVisibility,
    onSortingChange: handleSortingChange,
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
    setSorting((prev) => {
      const next = typeof updater === 'function' ? updater(prev) : updater
      return normalizeUsageStatsSorting(
        next,
        effectiveReportType,
        effectiveGroupBy,
        canViewAllUsageStatistics || isAgent
      )
    })
    setPagination((prev) => ({ ...prev, pageIndex: 0 }))
  }

  useEffect(() => {
    if (pagination.pageIndex <= pageCount - 1) return
    setPagination((prev) =>
      prev.pageIndex === 0 ? prev : { ...prev, pageIndex: 0 }
    )
  }, [pageCount, pagination.pageIndex])

  const handleApply = () => {
    const shouldRefresh = usageStatsFiltersEqual(
      filters,
      appliedFilters,
      reportConfig
    )
    setPagination((prev) => ({ ...prev, pageIndex: 0 }))
    setAppliedFilters(filters)
    if (shouldRefresh) {
      refetch().catch(() => undefined)
    }
  }

  const handleReset = () => {
    const defaultGroupBy = isAgent
      ? getAgentDefaultGroupBy(effectiveViewType)
      : getDefaultUsageStatsGroupBy(
          effectiveReportType,
          canViewAllUsageStatistics
        )
    setGroupBy(defaultGroupBy)
    if (isAgent) setSummaryDimension('user')
    setFilters(defaultFilters)
    setAppliedFilters(defaultFilters)
    setPagination(defaultUsageStatsPagination)
    setColumnVisibility(defaultUsageStatsColumnVisibility)
    setSorting(
      getDefaultUsageStatsSorting(
        effectiveReportType,
        defaultGroupBy,
        canViewAllUsageStatistics || isAgent
      )
    )
  }

  const handleExport = async () => {
    if (!data?.success) {
      toast.error(t('Failed to load usage statistics'))
      return
    }
    setExporting(true)
    try {
      await downloadUsageStatsCsv(
        effectiveReportType,
        baseParams,
        statsDataScope
      )
    } catch (error) {
      toast.error(
        error instanceof Error && error.message
          ? error.message
          : t('Failed to load usage statistics')
      )
    } finally {
      setExporting(false)
    }
  }
  const handleReprice = async () => {
    const { start_date, end_date } = rebuildDateRange
    if (!start_date || !end_date) {
      toast.error(t('Please select a date range'))
      return
    }
    setRepricing(true)
    try {
      const result = await repriceUsageStats({ start_date, end_date })
      if (!result.success) {
        toast.error(result.message || t('Failed to refresh costs and profit'))
        return
      }
      toast.success(t('Cost and profit refresh started'))
      setRepriceOpen(false)
    } catch (error) {
      toast.error(
        error instanceof Error && error.message
          ? error.message
          : t('Failed to refresh costs and profit')
      )
    } finally {
      setRepricing(false)
    }
  }
  const handleRebuild = async () => {
    const { start_date, end_date } = rebuildDateRange
    if (!start_date || !end_date) {
      toast.error(t('Please select a date range'))
      return
    }
    setRebuilding(true)
    try {
      const result = await rebuildUsageStats({ start_date, end_date })
      if (!result.success) {
        toast.error(result.message || t('Failed to rebuild usage statistics'))
        return
      }
      toast.success(t('Usage statistics rebuild started'))
      setRebuildOpen(false)
    } catch (error) {
      toast.error(
        error instanceof Error && error.message
          ? error.message
          : t('Failed to rebuild usage statistics')
      )
    } finally {
      setRebuilding(false)
    }
  }
  const handleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Enter') handleApply()
  }

  const handleReportTypeChange = (nextType: UsageStatsViewType) => {
    if (nextType === effectiveViewType) return
    if (nextType === 'intraday') {
      if (!canViewAllUsageStatistics) return
      setReportType(nextType)
      return
    }
    const nextFilters = {
      ...defaultFilters,
      startTime: filters.startTime,
      endTime: filters.endTime,
    }
    setPagination((prev) => ({ ...prev, pageIndex: 0 }))
    setFilters(nextFilters)
    setAppliedFilters(nextFilters)
    if (isAgent && nextType === 'summary') setSummaryDimension('user')
    const nextGroupBy = isAgent
      ? getAgentDefaultGroupBy(nextType)
      : getDefaultUsageStatsGroupBy(nextType, canViewAllUsageStatistics)
    setGroupBy(nextGroupBy)
    setColumnVisibility(defaultUsageStatsColumnVisibility)
    setSorting(
      getDefaultUsageStatsSorting(
        nextType,
        nextGroupBy,
        canViewAllUsageStatistics || isAgent
      )
    )
    setReportType(nextType)
  }

  const handleGroupByChange = (nextGroupBy: UsageStatsGroupBy) => {
    if (nextGroupBy === effectiveGroupBy) return
    setPagination((prev) => ({ ...prev, pageIndex: 0 }))
    setColumnVisibility(defaultUsageStatsColumnVisibility)
    setSorting(
      getDefaultUsageStatsSorting(
        effectiveReportType,
        nextGroupBy,
        canViewAllUsageStatistics || isAgent
      )
    )
    setGroupBy(nextGroupBy)
  }

  const reportTypeItems = useMemo(
    () =>
      (isAgent ? (['summary', 'user'] as UsageStatsViewType[]) : reportTypes)
        .filter(
          (type) =>
            isAgent ||
            canViewAllUsageStatistics ||
            (type !== 'intraday' && type !== 'channel' && type !== 'profit')
        )
        .map((type) => ({
          value: type,
          label: t(
            getReportTypeLabel(type, canViewAllUsageStatistics, isAgent)
          ),
        })),
    [canViewAllUsageStatistics, isAgent, t]
  )

  const reportTypeFilter = (
    <LogsFilterField className='w-full max-w-full sm:w-fit sm:shrink-0'>
      <div
        role='tablist'
        aria-label={t('Report Type')}
        className='no-scrollbar border-border bg-muted text-muted-foreground inline-flex h-8 max-w-full items-center gap-0.5 overflow-x-auto rounded-lg border p-[3px]'
      >
        {reportTypeItems.map((item) => {
          const active = item.value === effectiveViewType
          return (
            <button
              key={item.value}
              type='button'
              role='tab'
              aria-selected={active}
              className={cn(
                'h-[calc(100%-1px)] shrink-0 rounded-md px-2 text-sm font-medium whitespace-nowrap transition-all focus-visible:ring-ring/50 focus-visible:ring-3 focus-visible:outline-none',
                active
                  ? 'bg-background text-foreground shadow-sm dark:border-input dark:bg-input/30'
                  : 'hover:text-foreground'
              )}
              onClick={() => handleReportTypeChange(item.value)}
            >
              {item.label}
            </button>
          )
        })}
      </div>
    </LogsFilterField>
  )
  const groupByItems = useMemo(
    () =>
      getUsageStatsGroupByItems(
        effectiveReportType,
        canViewAllUsageStatistics
      ).map((item) => ({
        value: item.value,
        label: t(item.label),
      })),
    [canViewAllUsageStatistics, effectiveReportType, t]
  )
  const agentSummaryDimensionItems = useMemo(
    () => [
      { value: 'user' as const, label: t('User') },
      { value: 'date' as const, label: t('Date') },
    ],
    [t]
  )
  const agentSummaryDimensionFilter =
    isAgent && effectiveViewType === 'summary' ? (
      <LogsFilterField>
        <Select
          items={agentSummaryDimensionItems}
          value={summaryDimension}
          onValueChange={(value) => {
            if (value !== 'user' && value !== 'date') return
            setSummaryDimension(value)
            setPagination((prev) => ({ ...prev, pageIndex: 0 }))
            setColumnVisibility(defaultUsageStatsColumnVisibility)
            setSorting(
              getDefaultUsageStatsSorting(
                value === 'user' ? 'user' : 'summary',
                value,
                true
              )
            )
          }}
        >
          <SelectTrigger aria-label={t('Dimension')}>
            <SelectValue>
              {agentSummaryDimensionItems.find(
                (item) => item.value === summaryDimension
              )?.label ?? t('Dimension')}
            </SelectValue>
          </SelectTrigger>
          <SelectContent alignItemWithTrigger={false}>
            <SelectGroup>
              {agentSummaryDimensionItems.map((item) => (
                <SelectItem key={item.value} value={item.value}>
                  {item.label}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>
      </LogsFilterField>
    ) : null
  const groupByFilter =
    groupByItems.length > 0 ? (
      <LogsFilterField>
        <Select
          items={groupByItems}
          value={effectiveGroupBy}
          onValueChange={(value) => {
            if (
              value !== null &&
              isUsageStatsGroupByValue(value) &&
              groupByItems.some((item) => item.value === value)
            ) {
              handleGroupByChange(value)
            }
          }}
        >
          <SelectTrigger aria-label={t('Dimension')}>
            <SelectValue>
              {groupByItems.find((item) => item.value === effectiveGroupBy)
                ?.label ?? t('Dimension')}
            </SelectValue>
          </SelectTrigger>
          <SelectContent alignItemWithTrigger={false}>
            <SelectGroup>
              {groupByItems.map((item) => (
                <SelectItem key={item.value} value={item.value}>
                  {item.label}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>
      </LogsFilterField>
    ) : null
  const dateRangeFilter = (
    <LogsFilterField>
      <UsageStatsDateRangePicker
        start={filters.startTime}
        end={filters.endTime}
        onChange={({ start, end }) => {
          setFilters((prev) => ({
            ...prev,
            startTime: start,
            endTime: end,
          }))
        }}
      />
    </LogsFilterField>
  )
  const modelFilter = (
    <LogsFilterField>
      <LogsFilterInput
        placeholder={t('Model Name')}
        value={filters.modelName}
        onKeyDown={handleKeyDown}
        onChange={(event) =>
          setFilters((prev) => ({
            ...prev,
            modelName: event.target.value,
          }))
        }
      />
    </LogsFilterField>
  )
  const visibleModelFilter = reportConfig.showModelFilter ? modelFilter : null
  const showChannelFilter =
    reportConfig.showPrimaryChannelFilter ||
    reportConfig.showAdvancedChannelFilter
  const channelFilter = showChannelFilter ? (
    <LogsFilterField>
      <LogsFilterInput
        placeholder={t('Channel ID')}
        value={filters.channelId}
        onKeyDown={handleKeyDown}
        onChange={(event) =>
          setFilters((prev) => ({
            ...prev,
            channelId: event.target.value,
          }))
        }
      />
    </LogsFilterField>
  ) : null
  const tokenNameFilter = reportConfig.showTokenNameFilter ? (
    <LogsFilterField>
      <LogsFilterInput
        placeholder={t('Token Name')}
        value={filters.tokenName}
        onKeyDown={handleKeyDown}
        onChange={(event) =>
          setFilters((prev) => ({
            ...prev,
            tokenName: event.target.value,
          }))
        }
      />
    </LogsFilterField>
  ) : null
  const usernameFilter = reportConfig.showUsernameFilter ? (
    <LogsFilterField>
      {isAgent ? (
        <LogUsernameFilterCombobox
          dataScope='managed'
          value={filters.username}
          onValueChange={(value) =>
            setFilters((prev) => ({ ...prev, username: value || '' }))
          }
        />
      ) : (
        <LogsFilterInput
          placeholder={t('Username')}
          value={filters.username}
          onKeyDown={handleKeyDown}
          onChange={(event) =>
            setFilters((prev) => ({
              ...prev,
              username: event.target.value,
            }))
          }
        />
      )}
    </LogsFilterField>
  ) : null
  const userRemarkFilter = reportConfig.showUserRemarkFilter ? (
    <LogsFilterField>
      <LogsFilterInput
        placeholder={t('User Remark')}
        value={filters.userRemark}
        onKeyDown={handleKeyDown}
        onChange={(event) =>
          setFilters((prev) => ({
            ...prev,
            userRemark: event.target.value,
          }))
        }
      />
    </LogsFilterField>
  ) : null
  const inlineProfitUserRemark =
    effectiveReportType === 'profit' && effectiveGroupBy === 'user'
  const advancedFilters = inlineProfitUserRemark ? null : userRemarkFilter
  const primaryChannelFilter = showChannelFilter ? channelFilter : null
  let reportFilters: ReactNode
  if (effectiveReportType === 'profit' && effectiveGroupBy === 'user') {
    reportFilters = (
      <>
        {usernameFilter}
        {userRemarkFilter}
      </>
    )
  } else if (
    effectiveReportType === 'profit' &&
    effectiveGroupBy === 'channel'
  ) {
    reportFilters = (
      <>
        {primaryChannelFilter}
        {visibleModelFilter}
      </>
    )
  } else if (effectiveReportType === 'profit') {
    reportFilters = (
      <>
        {usernameFilter}
        {primaryChannelFilter}
        {visibleModelFilter}
      </>
    )
  } else if (effectiveReportType === 'summary') {
    reportFilters = (
      <>
        {visibleModelFilter}
        {usernameFilter}
        {primaryChannelFilter}
        {tokenNameFilter}
      </>
    )
  } else {
    reportFilters = (
      <>
        {visibleModelFilter}
        {primaryChannelFilter}
        {usernameFilter}
        {tokenNameFilter}
      </>
    )
  }
  const hasActiveFilters = !usageStatsFiltersEqual(
    filters,
    defaultFilters,
    reportConfig
  )
  const hasCustomSorting = !usageStatsSortingEqual(
    sorting,
    getDefaultUsageStatsSorting(
      effectiveReportType,
      effectiveGroupBy,
      canViewAllUsageStatistics || isAgent
    )
  )
  const advancedFilterCount = Number(
    !inlineProfitUserRemark &&
      reportConfig.showUserRemarkFilter &&
      filters.userRemark !== ''
  )
  const canReset =
    hasActiveFilters ||
    hasCustomSorting ||
    effectiveGroupBy !==
      (isAgent
        ? getAgentDefaultGroupBy(effectiveViewType)
        : getDefaultUsageStatsGroupBy(
            effectiveReportType,
            canViewAllUsageStatistics
          ))
  const totals = loadFailed ? undefined : data?.data?.totals
  const statsBar = (
    <div className='flex flex-wrap items-center gap-1.5'>
      {data?.data?.latest_date && (
        <StatusBadge
          label={`${t('Through')} ${data.data.latest_date}`}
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
      <UsageStatsTotalsBadges
        totals={totals}
        loading={isFetching}
        showExtra={reportConfig.showVolumeTotals}
        visible={sensitiveVisible}
        showProfit={effectiveReportType === 'profit'}
      />
      {isAdmin && effectiveReportType === 'profit' && (
        <DropdownMenu modal={false}>
          <DropdownMenuTrigger
            render={
              <Button
                size='sm'
                variant='outline'
                className='min-w-28 justify-between'
                disabled={isFetching || repricing || rebuilding}
              />
            }
          >
            {t('Statistics Maintenance')}
            <ChevronDown className='size-4' />
          </DropdownMenuTrigger>
          <DropdownMenuContent align='end' className='w-56'>
            <DropdownMenuItem onClick={() => setRepriceOpen(true)}>
              {t('Refresh Costs and Profit')}
            </DropdownMenuItem>
            <DropdownMenuItem onClick={() => setRebuildOpen(true)}>
              {t('Rebuild Statistics from Logs')}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      )}
      <Button
        size='sm'
        variant='outline'
        onClick={handleExport}
        disabled={!data?.success || isFetching || exporting}
      >
        <Download className='size-4' />
        {t('Export CSV')}
      </Button>
    </div>
  )

  if (isIntraday) {
    return (
      <IntradayUsageStatisticsTable
        columns={intradayColumns}
        reportTypeFilter={reportTypeFilter}
      />
    )
  }

  return (
    <div className='flex h-full min-h-0 flex-col gap-3'>
      <LogsFilterToolbar
        table={table}
        compactPrimaryFilters
        viewOptionsKey={`${effectiveReportType}:${effectiveGroupBy}:${canViewAllUsageStatistics}:${isAdmin}`}
        primaryFilters={
          <>
            {reportTypeFilter}
            <div className='grid min-w-0 flex-1 grid-cols-1 gap-2 sm:grid-cols-[repeat(auto-fit,minmax(10rem,1fr))]'>
              {dateRangeFilter}
              {isAgent ? agentSummaryDimensionFilter : groupByFilter}
              {reportFilters}
              {advancedFilters}
            </div>
          </>
        }
        mobilePinnedFilters={
          <>
            {reportTypeFilter}
            {dateRangeFilter}
            {isAgent ? agentSummaryDimensionFilter : groupByFilter}
          </>
        }
        mobileFilters={
          <>
            {reportFilters}
            {advancedFilters}
          </>
        }
        stats={statsBar}
        hasActiveFilters={canReset}
        mobileFilterCount={
          Number(reportConfig.showModelFilter && filters.modelName !== '') +
          Number(reportConfig.showUsernameFilter && filters.username !== '') +
          advancedFilterCount +
          Number(
            inlineProfitUserRemark &&
              reportConfig.showUserRemarkFilter &&
              filters.userRemark !== ''
          ) +
          Number(showChannelFilter && filters.channelId !== '') +
          Number(reportConfig.showTokenNameFilter && filters.tokenName !== '')
        }
        onReset={handleReset}
        onSearch={handleApply}
        searchLoading={isFetching}
      />

      <DataTablePage
        key={`${effectiveReportType}:${effectiveGroupBy}:${visibleColumnKey}`}
        table={table}
        columns={columns as ColumnDef<UsageStatsRow>[]}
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
            : t('No data found for the selected range.')
        }
        skeletonKeyPrefix='usage-statistics-skeleton'
        tableClassName={cn(
          '[&_[data-slot=table]]:text-[13px] [&_[data-slot=table]_td]:text-[13px] [&_[data-slot=table]_td_*]:text-[13px] [&_[data-slot=table]_th]:text-[13px] [&_[data-slot=table]_th_*]:text-[13px]'
        )}
        tableHeaderClassName='bg-muted/30 sticky top-0 z-10'
        toolbar={null}
        className='min-h-0 flex-1'
        applyHeaderSize
      />
      {isAdmin && effectiveReportType === 'profit' && (
        <>
          <ConfirmDialog
            open={repriceOpen}
            onOpenChange={setRepriceOpen}
            title={t('Refresh Costs and Profit?')}
            desc={
              <div className='space-y-2 text-sm'>
                <p>
                  {t(
                    'This will refresh channel costs and profit for {{start}} to {{end}} using current channel cost rules.',
                    {
                      start: rebuildDateRange.start_date || '-',
                      end: rebuildDateRange.end_date || '-',
                    }
                  )}
                </p>
                <p>
                  {t(
                    'Usage, request counts, and token statistics will not change.'
                  )}
                </p>
              </div>
            }
            confirmText={t('Start Refresh')}
            isLoading={repricing}
            handleConfirm={handleReprice}
          />
          <ConfirmDialog
            open={rebuildOpen}
            onOpenChange={setRebuildOpen}
            title={t('Rebuild Usage Statistics from Logs?')}
            desc={
              <div className='space-y-2 text-sm'>
                <p>
                  {t(
                    'This will rescan consumption and refund logs from {{start}} to {{end}} and overwrite all usage statistics in this date range.',
                    {
                      start: rebuildDateRange.start_date || '-',
                      end: rebuildDateRange.end_date || '-',
                    }
                  )}
                </p>
                <p>
                  {t(
                    'This operation may cause high database load. Run it during off-peak hours.'
                  )}
                </p>
              </div>
            }
            confirmText={t('Start Rebuild')}
            isLoading={rebuilding}
            handleConfirm={handleRebuild}
          />
        </>
      )}
    </div>
  )
}

function usageStatsFiltersEqual(
  left: UsageStatsFilters,
  right: UsageStatsFilters,
  config: UsageStatsReportConfig
) {
  return (
    sameDate(left.startTime, right.startTime) &&
    sameDate(left.endTime, right.endTime) &&
    (!config.includeModelParam || left.modelName === right.modelName) &&
    (!config.includeChannelParam || left.channelId === right.channelId) &&
    (!config.includeUsernameParam || left.username === right.username) &&
    (!config.includeUserRemarkParam || left.userRemark === right.userRemark) &&
    (!config.includeTokenNameParam || left.tokenName === right.tokenName)
  )
}

function sameDate(left?: Date, right?: Date) {
  return (left?.getTime() ?? 0) === (right?.getTime() ?? 0)
}

function usageStatsSortingEqual(left: SortingState, right: SortingState) {
  return (
    left.length === right.length &&
    left.every(
      (item, index) =>
        item.id === right[index]?.id && item.desc === right[index]?.desc
    )
  )
}

function UsageStatsTotalsBadges(props: {
  totals?: UsageStatsTotals | UsageProfitTotals
  loading: boolean
  showExtra: boolean
  visible: boolean
  showProfit: boolean
}) {
  const { t } = useTranslation()
  const totals = props.totals
  const volumeTotals = props.showExtra
    ? (totals as UsageStatsTotals | undefined)
    : undefined
  const profitTotals = props.showProfit
    ? (totals as UsageProfitTotals | undefined)
    : undefined
  const cacheWrite5m = volumeTotals?.cache_write_5m_tokens || 0
  const cacheWrite1h = volumeTotals?.cache_write_1h_tokens || 0
  const hasTieredCache = cacheWrite5m > 0 || cacheWrite1h > 0
  const cacheWriteTokens = hasTieredCache
    ? cacheWrite5m + cacheWrite1h
    : volumeTotals?.cache_write_tokens || 0
  const cacheTokens = (volumeTotals?.cache_read_tokens || 0) + cacheWriteTokens

  return (
    <>
      <UsageStatsTotalBadge
        label={t('Usage')}
        value={formatStatsBadgeValue(
          props.loading,
          props.visible,
          formatLogQuota(totals?.net_quota || 0)
        )}
        accent='bg-sky-500/70'
      />
      {props.showProfit && (
        <>
          <UsageStatsTotalBadge
            label={t('Channel Cost')}
            value={formatStatsBadgeValue(
              props.loading,
              props.visible,
              formatCostQuotaValue(profitTotals, t)
            )}
            accent='bg-amber-500/70'
          />
          <UsageStatsTotalBadge
            label={t('Gross Profit')}
            value={formatStatsBadgeValue(
              props.loading,
              props.visible,
              formatProfitQuotaValue(profitTotals, t)
            )}
            accent={
              (profitTotals?.gross_profit_quota || 0) < 0
                ? 'bg-rose-500/70'
                : 'bg-emerald-500/70'
            }
          />
        </>
      )}
      {props.showExtra && (
        <>
          <UsageStatsTotalBadge
            label={t('Count')}
            value={formatStatsBadgeValue(
              props.loading,
              props.visible,
              formatStatNumber(volumeTotals?.request_count || 0)
            )}
            accent='bg-rose-500/65'
          />
          <UsageStatsTotalBadge
            label={t('Main Tokens')}
            value={formatStatsBadgeValue(
              props.loading,
              props.visible,
              formatUsageStatsTokenTotal(volumeTotals?.total_tokens || 0)
            )}
            accent='bg-slate-400/70'
          />
          <UsageStatsTotalBadge
            label={t('Cache')}
            value={formatStatsBadgeValue(
              props.loading,
              props.visible,
              formatUsageStatsTokenTotal(cacheTokens)
            )}
            accent='bg-amber-500/70'
          />
        </>
      )}
    </>
  )
}

function UsageStatsTotalBadge(props: {
  label: string
  value: string | number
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

function formatStatsBadgeValue(
  loading: boolean,
  visible: boolean,
  value: string
) {
  if (loading) return '...'
  return visible ? value : '••••'
}

function formatUsageStatsTokenTotal(value: number | null | undefined) {
  if (value == null || Number.isNaN(value)) return '-'
  const absValue = Math.abs(value)
  const units = ['', 'K', 'M', 'B', 'T', 'P']
  let scaled = absValue
  let unitIndex = 0

  while (scaled >= 1000 && unitIndex < units.length - 1) {
    scaled /= 1000
    unitIndex += 1
  }

  const sign = value < 0 ? '-' : ''
  if (unitIndex === 0) return `${sign}${Math.round(scaled).toLocaleString()}`
  return `${sign}${scaled.toFixed(2)}${units[unitIndex]}`
}

function hasUnconfiguredCost(row?: { cost_unconfigured_count?: number }) {
  return (row?.cost_unconfigured_count || 0) > 0
}

function hasExcludedCost(row?: { excluded_cost_count?: number }) {
  return (row?.excluded_cost_count || 0) > 0
}

function getUsageProfitRow(
  row: UsageStatsRow
): UsageProfitStatsRow | undefined {
  return 'gross_profit_quota' in row ? row : undefined
}

function formatCostQuotaValue(
  totals: UsageProfitTotals | undefined,
  t: (key: string) => string
) {
  if (hasUnconfiguredCost(totals)) return t('Unconfigured')
  return formatLogQuota(totals?.cost_quota || 0)
}

function formatProfitQuotaValue(
  totals: UsageProfitTotals | undefined,
  t: (key: string) => string
) {
  if (hasUnconfiguredCost(totals)) return t('Unconfigured')
  return formatLogQuota(totals?.gross_profit_quota || 0)
}

function useUsageStatisticsColumns(
  reportType: UsageStatsReportType,
  groupBy: UsageStatsGroupBy,
  canViewAll: boolean,
  canOpenUserDialog: boolean,
  isManaged = false
): ColumnDef<UsageStatsRow>[] {
  const { t } = useTranslation()
  return useMemo(() => {
    const baseColumns: ColumnDef<UsageStatsRow>[] = []
    if (
      shouldShowUsageStatsDateColumn(reportType, groupBy, canViewAll, isManaged)
    ) {
      baseColumns.push(dateColumn(t('Date')))
    }

    if (reportType === 'channel') {
      if (groupBy === 'channel' || groupBy === 'date' || groupBy === 'detail') {
        baseColumns.push(channelColumn(t('Channel')))
      }
      if (groupBy === 'detail') {
        baseColumns.push(modelColumn(t('Model')))
      }
    } else if (reportType === 'user') {
      if (
        (canViewAll || isManaged) &&
        (groupBy === 'user' || groupBy === 'date' || groupBy === 'detail')
      ) {
        baseColumns.push(userColumn(t, canOpenUserDialog))
      }
      if (groupBy === 'detail') {
        baseColumns.push(
          tokenColumn(t),
          modelColumn(t('Model')),
          billingSourceColumn(t)
        )
      }
    } else if (reportType === 'profit') {
      if (canViewAll) {
        if (groupBy === 'user' || groupBy === 'detail') {
          baseColumns.push(profitUserColumn(t, canOpenUserDialog))
        }
        if (groupBy === 'channel' || groupBy === 'detail') {
          baseColumns.push(channelColumn(t('Channel')))
        }
        if (groupBy === 'detail') {
          baseColumns.push(modelColumn(t('Model')))
        }
      }
    }

    if (reportType === 'profit') {
      baseColumns.push(
        numberColumn('request_count', t('Requests'), 96),
        quotaColumn('gross_quota', t('Consumption'), 'positive', 112),
        quotaColumn('refund_quota', t('Refund'), 'negative', 96),
        quotaColumn('net_quota', t('Net Consumption'), (value) =>
          value < 0 ? 'negative' : 'neutral'
        ),
        costBaseQuotaColumn(t),
        costQuotaColumn('cost_quota', t('Channel Cost'), 'cost', t),
        costQuotaColumn(
          'gross_profit_quota',
          t('Gross Profit'),
          (value) => (value < 0 ? 'negative' : 'positive'),
          t
        ),
        profitRateColumn(t)
      )
    } else {
      baseColumns.push(
        numberColumn('request_count', t('Requests'), 96),
        tokenUsageColumn(t),
        cacheColumn(t),
        quotaColumn('gross_quota', t('Consumption'), 'positive', 112),
        quotaColumn('refund_quota', t('Refund'), 'negative', 96),
        quotaColumn('net_quota', t('Net Consumption'), (value) =>
          value < 0 ? 'negative' : 'neutral'
        )
      )
    }

    if (reportType === 'summary') {
      if (canViewAll) {
        baseColumns.push(
          numberColumn('active_user_count', t('Active Users'), 104),
          numberColumn('active_channel_count', t('Active Channels'), 112)
        )
      }
      baseColumns.push(
        numberColumn('active_model_count', t('Active Models'), 104)
      )
    }

    return baseColumns
  }, [canOpenUserDialog, canViewAll, groupBy, isManaged, reportType, t])
}

function shouldShowUsageStatsDateColumn(
  reportType: UsageStatsReportType,
  groupBy: UsageStatsGroupBy,
  canViewAll: boolean,
  isManaged = false
) {
  if (reportType === 'profit') return groupBy === 'date'
  if (reportType === 'summary') return true
  if (isManaged && reportType === 'user' && groupBy === 'user') return false
  if (!canViewAll) return true
  return groupBy === 'date' || groupBy === 'detail'
}

function userColumn(
  t: (key: string) => string,
  canOpenUserDialog: boolean
): ColumnDef<UsageStatsRow> {
  return {
    id: 'user',
    accessorFn: (row) => ('username' in row ? row.username : ''),
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title={t('User')} />
    ),
    cell: function UsageStatsUserCell({ row }) {
      const { sensitiveVisible, setSelectedUserId, setUserInfoDialogOpen } =
        useUsageLogsContext()
      const original = row.original
      const username = 'username' in original ? original.username : ''
      const userRemark =
        'user_remark' in original ? original.user_remark?.trim() || '' : ''
      const userId = 'user_id' in original ? original.user_id : 0
      const displayName = username || (userId > 0 ? `#${userId}` : '-')
      const maskedName = sensitiveVisible ? displayName : '••••'
      const maskedRemark = sensitiveVisible ? userRemark : '••••'
      const nameNode = (
        <TooltipProvider delay={300}>
          <Tooltip>
            <TooltipTrigger
              render={
                <span className='text-muted-foreground block max-w-[140px] truncate text-sm hover:underline' />
              }
            >
              {maskedName}
            </TooltipTrigger>
            {sensitiveVisible && displayName.length > 12 && (
              <TooltipContent side='top'>{displayName}</TooltipContent>
            )}
          </Tooltip>
        </TooltipProvider>
      )
      const remarkNode = userRemark ? (
        <TooltipProvider delay={300}>
          <Tooltip>
            <TooltipTrigger
              render={
                <span className='text-muted-foreground/65 block max-w-[140px] truncate text-xs leading-snug' />
              }
            >
              {maskedRemark}
            </TooltipTrigger>
            {sensitiveVisible && userRemark.length > 14 && (
              <TooltipContent side='top' className='max-w-xs break-all'>
                {userRemark}
              </TooltipContent>
            )}
          </Tooltip>
        </TooltipProvider>
      ) : null
      const content = (
        <>
          <Avatar className='ring-border/60 size-6 ring-1 max-sm:hidden'>
            <AvatarFallback
              className={cn(
                'text-[11px] font-semibold',
                !sensitiveVisible && 'bg-muted text-muted-foreground'
              )}
              style={
                sensitiveVisible ? getUserAvatarStyle(displayName) : undefined
              }
            >
              {sensitiveVisible ? getUserAvatarFallback(displayName) : '•'}
            </AvatarFallback>
          </Avatar>
          <span className='flex min-w-0 flex-col gap-0.5'>
            {nameNode}
            {remarkNode}
          </span>
        </>
      )

      if (canOpenUserDialog && userId > 0) {
        return (
          <button
            type='button'
            className='flex min-w-0 items-center gap-1.5 text-left'
            onClick={(e) => {
              e.stopPropagation()
              setSelectedUserId(userId)
              setUserInfoDialogOpen(true)
            }}
          >
            {content}
          </button>
        )
      }

      return <div className='flex min-w-0 items-center gap-1.5'>{content}</div>
    },
    meta: { label: t('User') },
    size: 170,
  }
}

function profitUserColumn(
  t: TFunction,
  canOpenUserDialog: boolean
): ColumnDef<UsageStatsRow> {
  return {
    id: 'user',
    accessorFn: (row) => ('username' in row ? row.username : ''),
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title={t('User')} />
    ),
    cell: function UsageProfitUserCell({ row }) {
      const { sensitiveVisible, setSelectedUserId, setUserInfoDialogOpen } =
        useUsageLogsContext()
      const original = row.original
      const username = 'username' in original ? original.username : ''
      const userRemark =
        'user_remark' in original ? original.user_remark?.trim() || '' : ''
      const userId = 'user_id' in original ? original.user_id : 0
      const profitRow = getUsageProfitRow(original)
      const excludedCostCount =
        (profitRow?.channel_id || 0) === 0
          ? profitRow?.excluded_cost_count || 0
          : 0
      const excludedNetQuota = profitRow?.excluded_net_quota || 0
      const displayName = username || (userId > 0 ? `#${userId}` : '-')
      const maskedName = sensitiveVisible ? displayName : '••••'
      const maskedRemark = sensitiveVisible ? userRemark : '••••'
      const content = (
        <>
          <Avatar className='ring-border/60 size-6 ring-1 max-sm:hidden'>
            <AvatarFallback
              className={cn(
                'text-[11px] font-semibold',
                !sensitiveVisible && 'bg-muted text-muted-foreground'
              )}
              style={
                sensitiveVisible ? getUserAvatarStyle(displayName) : undefined
              }
            >
              {sensitiveVisible ? getUserAvatarFallback(displayName) : '•'}
            </AvatarFallback>
          </Avatar>
          <span className='flex min-w-0 flex-col gap-0.5'>
            <span className='flex min-w-0 items-center gap-1'>
              <TooltipProvider delay={300}>
                <Tooltip>
                  <TooltipTrigger
                    render={
                      <span className='text-muted-foreground block max-w-[150px] truncate text-sm hover:underline' />
                    }
                  >
                    {maskedName}
                  </TooltipTrigger>
                  {sensitiveVisible && displayName.length > 12 && (
                    <TooltipContent side='top'>{displayName}</TooltipContent>
                  )}
                </Tooltip>
              </TooltipProvider>
              {sensitiveVisible && excludedCostCount > 0 && (
                <TooltipProvider delay={200}>
                  <Tooltip>
                    <TooltipTrigger
                      render={
                        <span className='inline-flex shrink-0 cursor-help items-center text-amber-600 dark:text-amber-300' />
                      }
                    >
                      <HelpCircle className='size-3.5' aria-hidden='true' />
                    </TooltipTrigger>
                    <TooltipContent side='top' className='max-w-xs'>
                      {t(
                        'Historical deleted-channel usage was excluded from profit calculation: {{count}} rows, {{amount}} consumption.',
                        {
                          count: formatStatNumber(excludedCostCount),
                          amount: formatLogQuota(excludedNetQuota),
                        }
                      )}
                    </TooltipContent>
                  </Tooltip>
                </TooltipProvider>
              )}
            </span>
            {userRemark && (
              <TooltipProvider delay={300}>
                <Tooltip>
                  <TooltipTrigger
                    render={
                      <span className='text-muted-foreground/65 block max-w-[150px] truncate text-xs leading-snug' />
                    }
                  >
                    {maskedRemark}
                  </TooltipTrigger>
                  {sensitiveVisible && userRemark.length > 14 && (
                    <TooltipContent side='top' className='max-w-xs break-all'>
                      {userRemark}
                    </TooltipContent>
                  )}
                </Tooltip>
              </TooltipProvider>
            )}
          </span>
        </>
      )

      if (canOpenUserDialog && userId > 0) {
        return (
          <button
            type='button'
            className='flex min-w-0 items-center gap-1.5 text-left'
            onClick={(e) => {
              e.stopPropagation()
              setSelectedUserId(userId)
              setUserInfoDialogOpen(true)
            }}
          >
            {content}
          </button>
        )
      }

      return <div className='flex min-w-0 items-center gap-1.5'>{content}</div>
    },
    meta: { label: t('User') },
    size: 180,
  }
}

function tokenColumn(t: (key: string) => string): ColumnDef<UsageStatsRow> {
  return {
    id: 'token_name',
    accessorFn: (row) => ('token_name' in row ? row.token_name : ''),
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title={t('Token')} />
    ),
    cell: function UsageStatsTokenCell({ row }) {
      const { sensitiveVisible } = useUsageLogsContext()
      const original = row.original
      const tokenId = 'token_id' in original ? original.token_id : 0
      const tokenName = 'token_name' in original ? original.token_name : ''
      const displayName = tokenName || (tokenId > 0 ? `#${tokenId}` : '')
      if (!displayName) {
        return <span className='text-muted-foreground/60 text-xs'>-</span>
      }

      return (
        <TooltipProvider delay={300}>
          <Tooltip>
            <TooltipTrigger render={<div className='max-w-[180px]' />}>
              <StatusBadge
                label={sensitiveVisible ? displayName : '••••'}
                icon={KeyRound}
                copyText={sensitiveVisible ? displayName : undefined}
                size='sm'
                showDot={false}
                className='border-border/60 bg-muted/30 text-foreground h-6 max-w-full gap-1.5 overflow-hidden rounded-md border px-2 py-0.5 [font-family:var(--font-body)]'
              />
            </TooltipTrigger>
            {sensitiveVisible && displayName.length > 16 && (
              <TooltipContent side='top' className='max-w-xs break-all'>
                {displayName}
              </TooltipContent>
            )}
          </Tooltip>
        </TooltipProvider>
      )
    },
    meta: { label: t('Token') },
    size: 170,
  }
}

function channelColumn(title: string): ColumnDef<UsageStatsRow> {
  return {
    id: 'channel',
    accessorFn: (row) => ('channel_name' in row ? row.channel_name : ''),
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title={title} />
    ),
    cell: function UsageStatsChannelCell({ row }) {
      const { sensitiveVisible } = useUsageLogsContext()
      const original = row.original
      const channelId = 'channel_id' in original ? original.channel_id : 0
      const channelName =
        'channel_name' in original ? original.channel_name : ''
      if (!channelId && !channelName) {
        return <span className='text-muted-foreground/60 text-xs'>-</span>
      }

      return (
        <div className='flex w-[120px] max-w-[120px] flex-col gap-0.5'>
          {channelId > 0 ? (
            <StatusBadge
              label={`#${channelId}`}
              autoColor={String(channelId)}
              copyText={String(channelId)}
              size='sm'
              showDot={false}
              className='font-mono'
            />
          ) : null}
          {channelName && (
            <span className='text-muted-foreground/70 truncate [font-family:var(--font-body)] !text-xs'>
              {sensitiveVisible ? channelName : '••••'}
            </span>
          )}
        </div>
      )
    },
    meta: { label: title },
    size: 132,
  }
}

function modelColumn(title: string): ColumnDef<UsageStatsRow> {
  return {
    accessorKey: 'model_name',
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title={title} />
    ),
    cell: ({ row }) => {
      const original = row.original
      const modelName =
        'model_name' in original && original.model_name
          ? original.model_name
          : '-'
      const upstreamModelName =
        'upstream_model_name' in original ? original.upstream_model_name : ''
      const actualModel =
        upstreamModelName && upstreamModelName !== modelName
          ? upstreamModelName
          : undefined

      return (
        <div className='flex w-[240px] max-w-[240px] flex-col gap-0.5'>
          <ModelBadge modelName={modelName} actualModel={actualModel} />
        </div>
      )
    },
    meta: { label: title },
    size: 260,
  }
}

function tokenUsageColumn(
  t: (key: string) => string
): ColumnDef<UsageStatsRow> {
  return {
    id: 'tokens',
    accessorFn: (row) => getUsageVolumeRow(row)?.total_tokens ?? 0,
    enableSorting: true,
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title={t('Tokens')} />
    ),
    cell: ({ row }) => {
      const original = getUsageVolumeRow(row.original)
      if (!original) return null
      return (
        <div className='flex flex-col gap-0.5 font-mono text-xs tabular-nums'>
          <div className='font-medium'>
            <CompactTokenNumber value={original.prompt_tokens} /> /{' '}
            <CompactTokenNumber value={original.completion_tokens} />
          </div>
          <div className='text-muted-foreground/70 [font-family:var(--font-body)] text-[11px]'>
            {t('Total Tokens')}{' '}
            <CompactTokenNumber value={original.total_tokens} />
          </div>
        </div>
      )
    },
    meta: { label: t('Tokens') },
    size: 138,
  }
}

function cacheColumn(t: (key: string) => string): ColumnDef<UsageStatsRow> {
  return {
    id: 'cache_tokens',
    accessorFn: (row) => {
      const volumeRow = getUsageVolumeRow(row)
      return volumeRow
        ? volumeRow.cache_read_tokens + volumeRow.cache_write_tokens
        : 0
    },
    enableSorting: true,
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title={t('Cache')} />
    ),
    cell: ({ row }) => {
      const original = getUsageVolumeRow(row.original)
      if (!original) return null
      const hasTieredCache =
        original.cache_write_5m_tokens > 0 || original.cache_write_1h_tokens > 0

      return (
        <div className='flex flex-col gap-0.5 font-mono text-xs tabular-nums'>
          <div className='text-muted-foreground/70'>
            {t('Cache Read')}{' '}
            <CompactTokenNumber value={original.cache_read_tokens} />
          </div>
          <div className='text-muted-foreground/70'>
            {t('Cache Write')}{' '}
            <CompactTokenNumber
              value={
                hasTieredCache
                  ? original.cache_write_5m_tokens +
                    original.cache_write_1h_tokens
                  : original.cache_write_tokens
              }
            />
          </div>
        </div>
      )
    },
    meta: { label: t('Cache') },
    size: 126,
  }
}

function getUsageVolumeRow(row: UsageStatsRow): UsageStatsBaseRow | null {
  return 'total_tokens' in row ? row : null
}

function dateColumn(title: string): ColumnDef<UsageStatsRow> {
  return {
    accessorKey: 'stat_date',
    enableSorting: true,
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title={title} />
    ),
    cell: ({ row }) => (
      <span className='font-mono text-xs tabular-nums'>
        {String(row.getValue('stat_date') || '-')}
      </span>
    ),
    meta: { label: title },
    size: 104,
  }
}

function billingSourceColumn(
  t: (key: string) => string
): ColumnDef<UsageStatsRow> {
  return {
    id: 'billing_source',
    accessorFn: (row) => ('billing_source' in row ? row.billing_source : ''),
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title={t('Deduction Source')} />
    ),
    cell: ({ row }) => {
      const source = String(row.getValue('billing_source') || '').trim()
      const sourceMeta = getBillingSourceMeta(source, t)
      if (!sourceMeta) {
        return <span className='text-muted-foreground/60 text-xs'>-</span>
      }
      return (
        <StatusBadge
          label={sourceMeta.label}
          copyable={false}
          showDot={false}
          size='sm'
          className={cn(
            'border-border/60 bg-muted/40 h-6 rounded-md border px-2 [font-family:var(--font-body)]',
            sourceMeta.className
          )}
        />
      )
    },
    meta: { label: t('Deduction Source') },
    size: 88,
  }
}

function getBillingSourceMeta(source: string, t: (key: string) => string) {
  switch (source) {
    case 'wallet':
      return {
        label: t('Balance'),
        className: 'text-muted-foreground',
      }
    case 'subscription':
      return {
        label: t('Subscription'),
        className:
          'border-sky-200/50 bg-sky-50/35 text-sky-700 dark:border-sky-900/40 dark:bg-sky-950/15 dark:text-sky-300',
      }
    case 'default':
      return {
        label: t('Default'),
        className: 'text-muted-foreground',
      }
    case '':
      return null
    default:
      return {
        label: source,
        className: 'text-muted-foreground',
      }
  }
}

function numberColumn(
  key: string,
  title: string,
  size = 96
): ColumnDef<UsageStatsRow> {
  return {
    accessorKey: key,
    enableSorting: key === 'request_count',
    header: ({ column }) => (
      <DataTableColumnHeader
        column={column}
        title={title}
        className='justify-start text-left'
      />
    ),
    cell: ({ row }) => {
      const value = Number(row.getValue(key) || 0)
      return (
        <span className='block min-w-[4.5rem] text-left font-mono text-xs whitespace-nowrap tabular-nums'>
          {value.toLocaleString()}
        </span>
      )
    },
    meta: { label: title },
    size,
  }
}

function formatStatNumber(value: number) {
  return value.toLocaleString()
}

function CompactTokenNumber({ value }: { value: number }) {
  const exactValue = value.toLocaleString()
  return (
    <span title={exactValue} aria-label={exactValue} className='cursor-help'>
      {formatUsageStatsTokenTotal(value)}
    </span>
  )
}

type QuotaTone = 'positive' | 'negative' | 'neutral'
type QuotaToneResolver = QuotaTone | ((value: number) => QuotaTone)

function quotaColumn(
  key: string,
  title: string,
  tone: QuotaToneResolver,
  size = 120
): ColumnDef<UsageStatsRow> {
  return {
    accessorKey: key,
    enableSorting: key === 'net_quota',
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title={title} />
    ),
    cell: ({ row }) => {
      const value = Number(row.getValue(key) || 0)
      const resolvedTone = typeof tone === 'function' ? tone(value) : tone
      const quotaDisplay = splitQuotaDisplay(formatLogQuota(value))
      return (
        <span
          className={cn(
            'border-border/80 bg-muted/60 inline-flex h-6 w-fit items-center rounded-md border px-2 text-sm leading-none [font-family:var(--font-body)] font-semibold tabular-nums',
            resolvedTone === 'positive' &&
              'border-emerald-200/50 bg-emerald-50/35 text-emerald-700 dark:border-emerald-900/40 dark:bg-emerald-950/15 dark:text-emerald-300',
            resolvedTone === 'negative' &&
              'border-rose-200/50 bg-rose-50/35 text-rose-600 dark:border-rose-900/40 dark:bg-rose-950/15 dark:text-rose-300',
            resolvedTone === 'neutral' && 'text-foreground'
          )}
        >
          {quotaDisplay.prefix && (
            <span className='mr-1 opacity-75'>{quotaDisplay.prefix}</span>
          )}
          <span>{quotaDisplay.amount}</span>
        </span>
      )
    },
    meta: { label: title },
    size,
  }
}

type CostTone = 'cost' | 'positive' | 'negative' | 'neutral'
type CostToneResolver = CostTone | ((value: number) => CostTone)

function costBaseQuotaColumn(
  t: (key: string) => string
): ColumnDef<UsageStatsRow> {
  return {
    accessorKey: 'cost_base_quota',
    enableSorting: false,
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title={t('Cost Base')} />
    ),
    cell: ({ row }) => {
      const profitRow = getUsageProfitRow(row.original)
      const excluded =
        hasExcludedCost(profitRow) && (profitRow?.channel_id || 0) > 0
      if (excluded) {
        return (
          <span className='border-border/70 bg-muted/40 text-muted-foreground inline-flex h-6 w-fit items-center rounded-md border px-2 text-xs'>
            {t('Excluded')}
          </span>
        )
      }
      const value = Number(row.getValue('cost_base_quota') || 0)
      const quotaDisplay = splitQuotaDisplay(formatLogQuota(value))
      return (
        <span className='border-border/80 bg-muted/60 text-foreground inline-flex h-6 w-fit items-center rounded-md border px-2 [font-family:var(--font-body)] text-sm leading-none font-semibold tabular-nums'>
          {quotaDisplay.prefix && (
            <span className='mr-1 opacity-75'>{quotaDisplay.prefix}</span>
          )}
          <span>{quotaDisplay.amount}</span>
        </span>
      )
    },
    meta: { label: t('Cost Base') },
    size: 112,
  }
}

function costQuotaColumn(
  key: 'cost_quota' | 'gross_profit_quota',
  title: string,
  tone: CostToneResolver,
  t: (key: string) => string,
  size = 120
): ColumnDef<UsageStatsRow> {
  return {
    accessorKey: key,
    enableSorting: true,
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title={title} />
    ),
    cell: ({ row }) => {
      const profitRow = getUsageProfitRow(row.original)
      const unconfigured = (profitRow?.cost_unconfigured_count || 0) > 0
      const excluded =
        hasExcludedCost(profitRow) && (profitRow?.channel_id || 0) > 0
      const value = Number(row.getValue(key) || 0)
      const resolvedTone = typeof tone === 'function' ? tone(value) : tone
      const quotaDisplay = splitQuotaDisplay(formatLogQuota(value))
      if (unconfigured) {
        return (
          <span className='border-border/70 bg-muted/40 text-muted-foreground inline-flex h-6 w-fit items-center rounded-md border px-2 text-xs'>
            {t('Unconfigured')}
          </span>
        )
      }
      if (excluded) {
        return (
          <span className='border-border/70 bg-muted/40 text-muted-foreground inline-flex h-6 w-fit items-center rounded-md border px-2 text-xs'>
            {t('Excluded')}
          </span>
        )
      }
      return (
        <span
          className={cn(
            'border-border/80 bg-muted/60 inline-flex h-6 w-fit items-center rounded-md border px-2 text-sm leading-none [font-family:var(--font-body)] font-semibold tabular-nums',
            resolvedTone === 'cost' &&
              'border-amber-200/50 bg-amber-50/35 text-amber-700 dark:border-amber-900/40 dark:bg-amber-950/15 dark:text-amber-300',
            resolvedTone === 'positive' &&
              'border-emerald-200/50 bg-emerald-50/35 text-emerald-700 dark:border-emerald-900/40 dark:bg-emerald-950/15 dark:text-emerald-300',
            resolvedTone === 'negative' &&
              'border-rose-200/50 bg-rose-50/35 text-rose-600 dark:border-rose-900/40 dark:bg-rose-950/15 dark:text-rose-300',
            resolvedTone === 'neutral' && 'text-foreground'
          )}
        >
          {quotaDisplay.prefix && (
            <span className='mr-1 opacity-75'>{quotaDisplay.prefix}</span>
          )}
          <span>{quotaDisplay.amount}</span>
        </span>
      )
    },
    meta: { label: title },
    size,
  }
}

function profitRateColumn(
  t: (key: string) => string
): ColumnDef<UsageStatsRow> {
  return {
    id: 'profit_rate',
    accessorFn: (row) => getUsageProfitRate(getUsageProfitRow(row)),
    enableSorting: true,
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title={t('Gross Margin')} />
    ),
    cell: ({ row }) => {
      const rate = getUsageProfitRate(getUsageProfitRow(row.original))
      if (rate === undefined) {
        return <span className='text-muted-foreground/60 text-xs'>-</span>
      }
      return (
        <span
          className={cn(
            'font-mono text-xs font-semibold tabular-nums',
            rate < 0
              ? 'text-rose-600 dark:text-rose-300'
              : 'text-emerald-700 dark:text-emerald-300'
          )}
        >
          {(rate * 100).toFixed(2)}%
        </span>
      )
    },
    meta: { label: t('Gross Margin') },
    size: 104,
  }
}

function getUsageProfitRate(
  row: UsageProfitStatsRow | undefined
): number | undefined {
  if (
    !row ||
    (row.cost_unconfigured_count || 0) > 0 ||
    (hasExcludedCost(row) && (row.channel_id || 0) > 0)
  ) {
    return undefined
  }
  const effectiveNetQuota = row.net_quota - (row.excluded_net_quota || 0)
  if (effectiveNetQuota === 0) return undefined
  return (row.gross_profit_quota || 0) / effectiveNetQuota
}

function splitQuotaDisplay(value: string): { prefix: string; amount: string } {
  const trimmed = value.trim()
  const match = trimmed.match(/^([^0-9+-]*)([+-]?\d[\d.,]*(?:\.\d+)?)(.*)$/)
  if (!match) return { prefix: '', amount: trimmed }
  return {
    prefix: match[1],
    amount: `${match[2]}${match[3]}`.trim(),
  }
}

function buildUsageStatsParams(
  filters: UsageStatsFilters,
  config: UsageStatsReportConfig,
  groupBy?: UsageStatsGroupBy,
  sorting?: SortingState
): UsageStatsParams {
  const params: UsageStatsParams = {
    start_date: formatUsageStatsDate(filters.startTime),
    end_date: formatUsageStatsDate(filters.endTime),
  }
  if (config.includeModelParam) {
    params.model_name = filters.modelName || undefined
  }
  const sortParam = getUsageStatsSortParam(sorting)
  if (sortParam) {
    params.sort_by = sortParam.sortBy
    params.sort_order = sortParam.sortOrder
  }
  if (groupBy) {
    params.group_by = groupBy
  }
  if (config.includeChannelParam) {
    params.channel_id = toNumber(filters.channelId)
  }
  if (config.includeUsernameParam) {
    params.username = filters.username || undefined
  }
  if (config.includeUserRemarkParam) {
    params.user_remark = filters.userRemark || undefined
  }
  if (config.includeTokenNameParam) {
    params.token_name = filters.tokenName || undefined
  }
  return params
}

function getUsageStatsSortParam(
  sorting?: SortingState
): { sortBy: UsageStatsSortBy; sortOrder: UsageStatsSortOrder } | undefined {
  const sort = sorting?.[0]
  if (!sort) return undefined
  const sortBy = usageStatsSortableColumnMap[sort.id]
  if (!sortBy) return undefined
  return {
    sortBy,
    sortOrder: sort.desc ? 'desc' : 'asc',
  }
}

function normalizeUsageStatsSorting(
  sorting: SortingState,
  reportType: UsageStatsReportType,
  groupBy: UsageStatsGroupBy,
  canViewAll: boolean
): SortingState {
  const sort = sorting[0]
  if (!sort) {
    return getDefaultUsageStatsSorting(reportType, groupBy, canViewAll)
  }
  const allowedColumns = getUsageStatsSortableColumns(
    reportType,
    groupBy,
    canViewAll
  )
  if (!allowedColumns.has(sort.id)) {
    return getDefaultUsageStatsSorting(reportType, groupBy, canViewAll)
  }
  return [{ id: sort.id, desc: Boolean(sort.desc) }]
}

function getDefaultUsageStatsSorting(
  reportType: UsageStatsReportType,
  groupBy: UsageStatsGroupBy,
  canViewAll: boolean
): SortingState {
  if (canViewAll && reportType === 'profit' && groupBy !== 'date') {
    return [{ id: 'gross_profit_quota', desc: true }]
  }
  if (
    canViewAll &&
    (reportType === 'user' ||
      reportType === 'channel' ||
      reportType === 'profit') &&
    groupBy !== usageStatsGroupByDetail &&
    groupBy !== 'date'
  ) {
    return [
      {
        id: reportType === 'profit' ? 'gross_profit_quota' : 'net_quota',
        desc: true,
      },
    ]
  }
  return [{ id: 'stat_date', desc: true }]
}

function getUsageStatsSortableColumns(
  reportType: UsageStatsReportType,
  groupBy: UsageStatsGroupBy,
  canViewAll: boolean
) {
  const columns = new Set<string>([
    'request_count',
    'tokens',
    'cache_tokens',
    'net_quota',
  ])
  if (canViewAll && reportType === 'profit') {
    columns.add('cost_quota')
    columns.add('gross_profit_quota')
    columns.add('profit_rate')
  }
  if (shouldShowUsageStatsDateColumn(reportType, groupBy, canViewAll)) {
    columns.add('stat_date')
  }
  return columns
}

function getEffectiveUsageStatsGroupBy(
  reportType: UsageStatsReportType,
  groupBy: UsageStatsGroupBy,
  canViewAll: boolean
): UsageStatsGroupBy {
  if (!canViewAll) return usageStatsGroupByDetail
  const allowed = getUsageStatsGroupByItems(reportType, canViewAll).map(
    (item) => item.value
  )
  if (allowed.includes(groupBy)) return groupBy
  return getDefaultUsageStatsGroupBy(reportType, canViewAll)
}

function getDefaultUsageStatsGroupBy(
  reportType: UsageStatsReportType,
  canViewAll: boolean
): UsageStatsGroupBy {
  if (!canViewAll) return usageStatsGroupByDetail
  if (
    reportType === 'user' ||
    reportType === 'channel' ||
    reportType === 'profit'
  ) {
    return 'date'
  }
  return usageStatsGroupByDetail
}

function getUsageStatsGroupByItems(
  reportType: UsageStatsReportType,
  canViewAll: boolean
): Array<{ value: UsageStatsGroupBy; label: string }> {
  if (!canViewAll) return []
  if (reportType === 'user') {
    return [
      { value: 'date', label: 'Date' },
      { value: 'user', label: 'User' },
      { value: 'detail', label: 'Detail' },
    ]
  }
  if (reportType === 'channel') {
    return [
      { value: 'date', label: 'Date' },
      { value: 'channel', label: 'Channel' },
      { value: 'detail', label: 'Detail' },
    ]
  }
  if (reportType === 'profit') {
    return [
      { value: 'date', label: 'Date' },
      { value: 'user', label: 'User' },
      { value: 'channel', label: 'Channel' },
      { value: 'detail', label: 'Detail' },
    ]
  }
  return []
}

function isUsageStatsGroupByValue(value: string): value is UsageStatsGroupBy {
  return (
    value === 'detail' ||
    value === 'date' ||
    value === 'user' ||
    value === 'channel'
  )
}

function toNumber(value: string) {
  const n = Number(value)
  return Number.isFinite(n) && n > 0 ? n : undefined
}

function formatUsageStatsDate(date?: Date) {
  if (!date) return undefined
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}

function getReportTypeLabel(
  type: UsageStatsViewType,
  canViewAll: boolean,
  isAgent = false
) {
  switch (type) {
    case 'intraday':
      return 'Today Usage'
    case 'channel':
      return 'Channel Usage'
    case 'profit':
      return 'Profit Analysis'
    case 'user':
      if (isAgent) return 'Detail'
      return canViewAll ? 'User Usage' : 'Usage'
    default:
      return 'Summary'
  }
}

function getEffectiveUsageStatsReportType(
  type: UsageStatsViewType,
  canViewAll: boolean
): UsageStatsReportType {
  if (type === 'intraday') return 'summary'
  if (!canViewAll && (type === 'channel' || type === 'profit')) {
    return 'summary'
  }
  return type
}
