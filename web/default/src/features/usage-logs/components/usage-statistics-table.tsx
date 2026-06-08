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
import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import {
  type ColumnDef,
  getCoreRowModel,
  getPaginationRowModel,
  useReactTable,
} from '@tanstack/react-table'
import { Download } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { formatLogQuota } from '@/lib/format'
import { useIsAdmin } from '@/hooks/use-admin'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { DataTableColumnHeader, DataTablePage } from '@/components/data-table'
import { StatusBadge } from '@/components/status-badge'
import { downloadUsageStatsCsv, getUsageStats } from '../api'
import type {
  UsageStatsParams,
  UsageStatsReportType,
  UsageStatsRow,
} from '../types'
import {
  LogsFilterField,
  LogsFilterInput,
  LogsFilterToolbar,
} from './logs-filter-toolbar'

const reportTypes: UsageStatsReportType[] = ['summary', 'user', 'channel']
const datePresets = ['recent7', 'recent30', 'this_month', 'last_month'] as const

type DatePreset = (typeof datePresets)[number]

interface UsageStatsFilters {
  datePreset: DatePreset
  startDate: string
  endDate: string
  modelName: string
  groupName: string
  channelId: string
  userId: string
  tokenId: string
}

const defaultFilters: UsageStatsFilters = {
  datePreset: 'recent30',
  startDate: '',
  endDate: '',
  modelName: '',
  groupName: '',
  channelId: '',
  userId: '',
  tokenId: '',
}

export function UsageStatisticsTable() {
  const { t } = useTranslation()
  const isAdmin = useIsAdmin()
  const [reportType, setReportType] = useState<UsageStatsReportType>('summary')
  const [filters, setFilters] = useState<UsageStatsFilters>(defaultFilters)
  const [appliedFilters, setAppliedFilters] =
    useState<UsageStatsFilters>(defaultFilters)
  const [exporting, setExporting] = useState(false)

  const effectiveReportType =
    !isAdmin && reportType === 'channel' ? 'summary' : reportType

  const params = useMemo(
    () => buildUsageStatsParams(appliedFilters, isAdmin),
    [appliedFilters, isAdmin]
  )

  const { data, isLoading, isFetching, refetch } = useQuery({
    queryKey: ['usage-statistics', effectiveReportType, params, isAdmin],
    queryFn: async () => {
      try {
        const result = await getUsageStats(effectiveReportType, params, isAdmin)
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
            start_date: params.start_date || '',
            end_date: params.end_date || '',
            quota_per_unit: 0,
          },
        }
      }
    },
    placeholderData: (previousData, previousQuery) => {
      if (previousQuery?.queryKey[1] === effectiveReportType) {
        return previousData
      }
      return undefined
    },
  })

  const loadFailed = data?.success === false
  const rows = (loadFailed ? [] : data?.data?.items || []) as UsageStatsRow[]
  const columns = useUsageStatisticsColumns(effectiveReportType)

  const table = useReactTable({
    data: rows,
    columns: columns as ColumnDef<UsageStatsRow>[],
    getCoreRowModel: getCoreRowModel(),
    getPaginationRowModel: getPaginationRowModel(),
    initialState: {
      pagination: { pageIndex: 0, pageSize: 20 },
    },
  })

  const handleApply = () => {
    const shouldRefresh = usageStatsFiltersEqual(filters, appliedFilters)
    setAppliedFilters(filters)
    if (shouldRefresh) {
      refetch().catch(() => undefined)
    }
  }

  const handleReset = () => {
    setReportType('summary')
    setFilters(defaultFilters)
    setAppliedFilters(defaultFilters)
  }

  const handleExport = async () => {
    if (!data?.success) {
      toast.error(t('Failed to load usage statistics'))
      return
    }
    setExporting(true)
    try {
      await downloadUsageStatsCsv(effectiveReportType, params, isAdmin)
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

  const reportTypeFilter = (
    <LogsFilterField>
      <Select
        value={effectiveReportType}
        onValueChange={(value) => setReportType(value as UsageStatsReportType)}
      >
        <SelectTrigger className='h-8'>
          <SelectValue>
            {t(getReportTypeLabel(effectiveReportType))}
          </SelectValue>
        </SelectTrigger>
        <SelectContent>
          {reportTypes
            .filter((type) => isAdmin || type !== 'channel')
            .map((type) => (
              <SelectItem key={type} value={type}>
                {t(getReportTypeLabel(type))}
              </SelectItem>
            ))}
        </SelectContent>
      </Select>
    </LogsFilterField>
  )
  const datePresetFilter = (
    <LogsFilterField>
      <Select
        value={filters.datePreset}
        onValueChange={(value) =>
          setFilters((prev) => ({
            ...prev,
            datePreset: value as DatePreset,
            startDate: '',
            endDate: '',
          }))
        }
      >
        <SelectTrigger className='h-8'>
          <SelectValue>{t(getDatePresetLabel(filters.datePreset))}</SelectValue>
        </SelectTrigger>
        <SelectContent>
          {datePresets.map((preset) => (
            <SelectItem key={preset} value={preset}>
              {t(getDatePresetLabel(preset))}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </LogsFilterField>
  )
  const startDateFilter = (
    <LogsFilterField>
      <Input
        type='date'
        value={filters.startDate}
        onChange={(event) =>
          setFilters((prev) => ({
            ...prev,
            startDate: event.target.value,
          }))
        }
        className='h-8'
      />
    </LogsFilterField>
  )
  const endDateFilter = (
    <LogsFilterField>
      <Input
        type='date'
        value={filters.endDate}
        onChange={(event) =>
          setFilters((prev) => ({
            ...prev,
            endDate: event.target.value,
          }))
        }
        className='h-8'
      />
    </LogsFilterField>
  )
  const modelFilter = (
    <LogsFilterField>
      <LogsFilterInput
        placeholder={t('Model Name')}
        value={filters.modelName}
        onChange={(event) =>
          setFilters((prev) => ({
            ...prev,
            modelName: event.target.value,
          }))
        }
      />
    </LogsFilterField>
  )
  const groupFilter = (
    <LogsFilterField>
      <LogsFilterInput
        placeholder={t('Group')}
        value={filters.groupName}
        onChange={(event) =>
          setFilters((prev) => ({
            ...prev,
            groupName: event.target.value,
          }))
        }
      />
    </LogsFilterField>
  )
  const adminFilters = isAdmin ? (
    <>
      <LogsFilterField>
        <LogsFilterInput
          placeholder={t('Channel ID')}
          value={filters.channelId}
          onChange={(event) =>
            setFilters((prev) => ({
              ...prev,
              channelId: event.target.value,
            }))
          }
        />
      </LogsFilterField>
      <LogsFilterField>
        <LogsFilterInput
          placeholder={t('User ID')}
          value={filters.userId}
          onChange={(event) =>
            setFilters((prev) => ({
              ...prev,
              userId: event.target.value,
            }))
          }
        />
      </LogsFilterField>
      <LogsFilterField>
        <LogsFilterInput
          placeholder={t('Token ID')}
          value={filters.tokenId}
          onChange={(event) =>
            setFilters((prev) => ({
              ...prev,
              tokenId: event.target.value,
            }))
          }
        />
      </LogsFilterField>
    </>
  ) : null
  const advancedFilterCount = countUsageStatsAdvancedFilters(filters, isAdmin)
  const hasActiveFilters = !usageStatsFiltersEqual(filters, defaultFilters)

  return (
    <div className='space-y-3'>
      <LogsFilterToolbar
        table={table}
        primaryFilters={
          <>
            {reportTypeFilter}
            {datePresetFilter}
            {startDateFilter}
            {endDateFilter}
            {modelFilter}
          </>
        }
        advancedFilters={
          <>
            {groupFilter}
            {adminFilters}
          </>
        }
        mobilePinnedFilters={
          <>
            {reportTypeFilter}
            {datePresetFilter}
          </>
        }
        mobileFilters={
          <>
            {startDateFilter}
            {endDateFilter}
            {modelFilter}
            {groupFilter}
            {adminFilters}
          </>
        }
        stats={
          <div className='flex flex-wrap items-center gap-1.5'>
            {data?.data?.latest_date && (
              <StatusBadge
                label={`${t('Through')} ${data.data.latest_date}`}
                variant='neutral'
                copyable={false}
              />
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
        }
        hasActiveFilters={hasActiveFilters}
        hasAdvancedActiveFilters={advancedFilterCount > 0}
        advancedFilterCount={advancedFilterCount}
        mobileFilterCount={
          advancedFilterCount + countUsageStatsDateFilters(filters)
        }
        onReset={handleReset}
        onSearch={handleApply}
        searchLoading={isFetching}
      />

      <DataTablePage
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
        tableClassName='overflow-x-auto'
        tableHeaderClassName='bg-muted/30 sticky top-0 z-10'
        toolbar={null}
        paginationInFooter={false}
      />
    </div>
  )
}

function usageStatsFiltersEqual(
  left: UsageStatsFilters,
  right: UsageStatsFilters
) {
  return (
    left.datePreset === right.datePreset &&
    left.startDate === right.startDate &&
    left.endDate === right.endDate &&
    left.modelName === right.modelName &&
    left.groupName === right.groupName &&
    left.channelId === right.channelId &&
    left.userId === right.userId &&
    left.tokenId === right.tokenId
  )
}

function countUsageStatsDateFilters(filters: UsageStatsFilters) {
  return Number(filters.startDate !== '') + Number(filters.endDate !== '')
}

function countUsageStatsAdvancedFilters(
  filters: UsageStatsFilters,
  isAdmin: boolean
) {
  return (
    Number(filters.groupName !== '') +
    (isAdmin
      ? Number(filters.channelId !== '') +
        Number(filters.userId !== '') +
        Number(filters.tokenId !== '')
      : 0)
  )
}

function useUsageStatisticsColumns(
  reportType: UsageStatsReportType
): ColumnDef<UsageStatsRow>[] {
  const { t } = useTranslation()
  const baseColumns: ColumnDef<UsageStatsRow>[] = [
    textColumn('stat_date', t('Date'), 'w-[110px]'),
  ]

  if (reportType === 'channel') {
    baseColumns.push(
      numberColumn('channel_id', t('Channel ID')),
      textColumn('channel_name', t('Channel')),
      textColumn('model_name', t('Model')),
      textColumn('upstream_model_name', t('Upstream Model')),
      textColumn('group_name', t('Group')),
      booleanColumn('is_stream', t('Stream'))
    )
  } else if (reportType === 'user') {
    baseColumns.push(
      numberColumn('user_id', t('User ID')),
      textColumn('username', t('User')),
      numberColumn('token_id', t('Token ID')),
      textColumn('token_name', t('Token')),
      textColumn('model_name', t('Model')),
      textColumn('upstream_model_name', t('Upstream Model')),
      textColumn('group_name', t('Group')),
      textColumn('billing_source', t('Billing Source')),
      booleanColumn('is_stream', t('Stream'))
    )
  }

  baseColumns.push(
    numberColumn('request_count', t('Requests')),
    numberColumn('prompt_tokens', t('Input Tokens')),
    numberColumn('completion_tokens', t('Output Tokens')),
    numberColumn('total_tokens', t('Total Tokens')),
    numberColumn('cache_read_tokens', t('Cache Read')),
    numberColumn('cache_write_tokens', t('Cache Write')),
    quotaColumn('gross_quota', t('Consumption')),
    quotaColumn('refund_quota', t('Refund')),
    quotaColumn('net_quota', t('Net Consumption'))
  )

  if (reportType === 'summary') {
    baseColumns.push(
      numberColumn('active_user_count', t('Active Users')),
      numberColumn('active_channel_count', t('Active Channels')),
      numberColumn('active_model_count', t('Active Models'))
    )
  }

  return baseColumns
}

function textColumn(
  key: string,
  title: string,
  className?: string
): ColumnDef<UsageStatsRow> {
  return {
    accessorKey: key,
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title={title} />
    ),
    cell: ({ row }) => (
      <div className={className || 'max-w-[180px] truncate'}>
        {String(row.getValue(key) || '-')}
      </div>
    ),
    meta: { label: title },
  }
}

function numberColumn(key: string, title: string): ColumnDef<UsageStatsRow> {
  return {
    accessorKey: key,
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title={title} />
    ),
    cell: ({ row }) => {
      const value = Number(row.getValue(key) || 0)
      return <span className='font-mono'>{value.toLocaleString()}</span>
    },
    meta: { label: title },
  }
}

function booleanColumn(key: string, title: string): ColumnDef<UsageStatsRow> {
  return {
    accessorKey: key,
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title={title} />
    ),
    cell: ({ row }) => {
      const value = row.getValue(key) === true
      return (
        <StatusBadge
          label={value ? 'Y' : 'N'}
          variant={value ? 'info' : 'neutral'}
          copyable={false}
        />
      )
    },
    meta: { label: title },
  }
}

function quotaColumn(key: string, title: string): ColumnDef<UsageStatsRow> {
  return {
    accessorKey: key,
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title={title} />
    ),
    cell: ({ row }) => {
      const value = Number(row.getValue(key) || 0)
      return (
        <StatusBadge
          label={formatLogQuota(value)}
          variant='neutral'
          copyable={false}
        />
      )
    },
    meta: { label: title },
  }
}

function buildUsageStatsParams(
  filters: UsageStatsFilters,
  isAdmin: boolean
): UsageStatsParams {
  const params: UsageStatsParams = {
    date_preset: filters.datePreset,
    start_date: filters.startDate || undefined,
    end_date: filters.endDate || undefined,
    model_name: filters.modelName || undefined,
    group_name: filters.groupName || undefined,
  }
  if (isAdmin) {
    params.channel_id = toNumber(filters.channelId)
    params.user_id = toNumber(filters.userId)
    params.token_id = toNumber(filters.tokenId)
  }
  return params
}

function toNumber(value: string) {
  const n = Number(value)
  return Number.isFinite(n) && n > 0 ? n : undefined
}

function getReportTypeLabel(type: UsageStatsReportType) {
  switch (type) {
    case 'channel':
      return 'Channel Usage'
    case 'user':
      return 'User Usage'
    default:
      return 'Summary'
  }
}

function getDatePresetLabel(preset: DatePreset) {
  switch (preset) {
    case 'recent7':
      return 'Last 7 Days'
    case 'this_month':
      return 'This Month'
    case 'last_month':
      return 'Last Month'
    default:
      return 'Last 30 Days'
  }
}
