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
import { getRouteApi } from '@tanstack/react-router'
import type { ColumnDef, VisibilityState } from '@tanstack/react-table'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  DataTablePage,
  DataTableRow,
  useDataTable,
} from '@/components/data-table'
import {
  getAdminPlans,
  getSelfSubscriptionFull,
} from '@/features/subscriptions/api'
import { useMediaQuery } from '@/hooks'
import { useTableUrlState } from '@/hooks/use-table-url-state'
import { createServerError } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import {
  DEFAULT_LOGS_DATA,
  LOG_TYPE_ALL_VALUE,
  LOG_TYPE_ENUM,
} from '../constants'
import { shouldShowBillingSource } from '../lib/billing-source'
import { useColumnsByCategory } from '../lib/columns'
import { parseLogOther } from '../lib/format'
import { fetchLogsByCategory } from '../lib/utils'
import type { LogCategory } from '../types'
import { CommonLogsFilterBar } from './common-logs-filter-bar'
import { MaterialLogsFilterBar } from './material-logs-filter-bar'
import { SeedanceLogsFilterBar } from './seedance-logs-filter-bar'
import { TaskLogsFilterBar } from './task-logs-filter-bar'
import { UsageLogsMobileList } from './usage-logs-mobile-card'
import { useLogsViewScope } from './usage-logs-provider'

const route = getRouteApi('/_authenticated/usage-logs/$section')

const logTypeRowTint: Record<number, string> = {
  [LOG_TYPE_ENUM.ERROR]: 'bg-rose-50/40 dark:bg-rose-950/20',
  [LOG_TYPE_ENUM.REFUND]: 'bg-blue-50/30 dark:bg-blue-950/15',
}

// Warning tint for logs where a quota conversion saturated (admin-only marker).
// Takes precedence over the per-type tint since it flags a billing anomaly.
const quotaSaturationRowTint = 'bg-amber-50/60 dark:bg-amber-950/25'
const defaultColumnVisibility: VisibilityState = {}
const taskDefaultColumnVisibility: VisibilityState = {
  model: false,
  quota: false,
}
const videoDefaultColumnVisibility: VisibilityState = {
  type: false,
}

function getDefaultColumnVisibility(logCategory: LogCategory): VisibilityState {
  if (logCategory === 'task') return taskDefaultColumnVisibility
  if (logCategory === 'video' || logCategory === 'seedance') {
    return videoDefaultColumnVisibility
  }
  return defaultColumnVisibility
}

function getColumnVisibilityStorageKey(
  logCategory: LogCategory,
  dataScope: string
): string {
  let storageScope = 'managed'
  if (dataScope === 'all') {
    storageScope = 'admin'
  } else if (dataScope === 'self') {
    storageScope = 'user'
  }
  let version = ''
  if (logCategory === 'task') {
    version = ':v2'
  } else if (logCategory === 'video' || logCategory === 'seedance') {
    version = ':v3'
  }
  return `usage-logs:${logCategory}:${storageScope}:column-visibility${version}`
}

function deserializeLogTypeFilter(value: unknown): unknown[] {
  let values: unknown[] = []
  if (Array.isArray(value)) {
    values = value
  } else if (value) {
    values = [value]
  }
  return values.filter((item) => String(item) !== LOG_TYPE_ALL_VALUE)
}

interface UsageLogsTableProps {
  logCategory: LogCategory
}

export function UsageLogsTable({ logCategory }: UsageLogsTableProps) {
  const { t } = useTranslation()
  const scope = useLogsViewScope()
  const dataScope = logCategory === 'material' ? 'all' : scope.dataScope
  const showAdminFields = logCategory === 'material' || scope.showAdminFields
  const showUserFields = logCategory === 'material' || scope.showUserFields
  const isMobile = useMediaQuery('(max-width: 640px)')
  const searchParams = route.useSearch()
  const useCursor = logCategory === 'common'
  const { data: adminPlansResponse } = useQuery({
    queryKey: ['usage-log-billing-source', 'admin-plans'],
    queryFn: getAdminPlans,
    enabled: logCategory === 'common' && scope.isAdminView,
    staleTime: 5 * 60 * 1000,
  })
  const { data: selfSubscriptionResponse } = useQuery({
    queryKey: ['usage-log-billing-source', 'self-subscriptions'],
    queryFn: getSelfSubscriptionFull,
    enabled: logCategory === 'common' && !scope.isAdminView,
    staleTime: 5 * 60 * 1000,
  })
  const showBillingSource =
    logCategory === 'common' &&
    shouldShowBillingSource({
      isAdmin: scope.isAdminView,
      plans: adminPlansResponse?.data,
      subscriptions: selfSubscriptionResponse?.data?.subscriptions,
    })
  const getColumnClassName = useCallback(
    () => (logCategory === 'common' ? 'py-2' : 'py-3.5'),
    [logCategory]
  )
  const [cursorPages, setCursorPages] = useState<string[]>([''])
  const [cursorPageIndex, setCursorPageIndex] = useState(0)
  const cursor = cursorPages[cursorPageIndex] ?? ''

  const {
    columnFilters,
    onColumnFiltersChange,
    pagination,
    onPaginationChange,
    ensurePageInRange,
  } = useTableUrlState({
    search: route.useSearch(),
    navigate: route.useNavigate(),
    pagination: {
      defaultPage: 1,
      defaultPageSize:
        logCategory === 'video' || logCategory === 'seedance' || isMobile
          ? 20
          : 100,
    },
    globalFilter: { enabled: false },
    columnFilters: [
      {
        columnId: 'created_at',
        searchKey: 'type',
        type: 'array' as const,
        deserialize: deserializeLogTypeFilter,
      },
      { columnId: 'model_name', searchKey: 'model', type: 'string' as const },
      { columnId: 'token_name', searchKey: 'token', type: 'string' as const },
      { columnId: 'group', searchKey: 'group', type: 'string' as const },
      ...(showAdminFields
        ? [
            {
              columnId: 'channel',
              searchKey: 'channel',
              type: 'string' as const,
            },
          ]
        : []),
      ...(showUserFields
        ? [
            {
              columnId: 'username',
              searchKey: 'username',
              type: 'string' as const,
            },
          ]
        : []),
    ],
  })

  const cursorFilterKey = useMemo(
    () => JSON.stringify({ dataScope, searchParams, columnFilters }),
    [columnFilters, dataScope, searchParams]
  )
  useEffect(() => {
    if (!useCursor) return
    setCursorPages([''])
    setCursorPageIndex(0)
  }, [cursorFilterKey, useCursor])

  const { data, isLoading, isFetching } = useQuery({
    queryKey: [
      'logs',
      logCategory,
      dataScope,
      pagination.pageIndex + 1,
      pagination.pageSize,
      cursor,
      columnFilters,
      searchParams,
      scope.viewAccess,
      t,
    ],
    queryFn: async () => {
      const result = await fetchLogsByCategory({
        logCategory,
        dataScope,
        page: pagination.pageIndex + 1,
        pageSize: pagination.pageSize,
        searchParams,
        columnFilters,
        cursor: useCursor ? cursor : undefined,
        cursorMode: useCursor,
      })

      if (!result?.success) {
        throw createServerError(result, t('Failed to load logs'))
      }

      return result.data || DEFAULT_LOGS_DATA
    },
    placeholderData: (previousData, previousQuery) => {
      if (
        previousQuery?.queryKey[1] === logCategory &&
        previousQuery.queryKey[2] === dataScope &&
        previousQuery.queryKey[8] === scope.viewAccess
      ) {
        return previousData
      }
      return undefined
    },
  })

  const logs = data?.items || []
  const columns = useColumnsByCategory(
    logCategory,
    showAdminFields,
    showUserFields,
    scope.isRootView,
    showBillingSource
  )
  const isLoadingData = isLoading || (isFetching && !data)

  const tablePagination = useCursor
    ? { pageIndex: cursorPageIndex, pageSize: pagination.pageSize }
    : pagination
  const handlePaginationChange = useCursor
    ? (updater: Parameters<typeof onPaginationChange>[0]) => {
        const next =
          typeof updater === 'function' ? updater(tablePagination) : updater
        if (next.pageSize !== pagination.pageSize) {
          setCursorPages([''])
          setCursorPageIndex(0)
          onPaginationChange({ pageIndex: 0, pageSize: next.pageSize })
        }
      }
    : onPaginationChange
  const nextCursor = data?.next_cursor ?? ''
  const hasMore = data?.has_more === true
  const canLoadNextCursor = hasMore && !isFetching
  const currentCursorPage = cursorPageIndex + 1
  const cursorPageCount =
    cursorPages.length +
    (cursorPageIndex === cursorPages.length - 1 && canLoadNextCursor ? 1 : 0)
  const goToCursorPage = (page: number) => {
    const targetIndex = page - 1
    if (targetIndex >= 0 && targetIndex < cursorPages.length) {
      setCursorPageIndex(targetIndex)
      return
    }
    if (
      targetIndex !== cursorPages.length ||
      cursorPageIndex !== cursorPages.length - 1 ||
      !canLoadNextCursor ||
      !nextCursor
    ) {
      return
    }
    setCursorPages((pages) => [...pages, nextCursor])
    setCursorPageIndex(targetIndex)
  }

  const { table } = useDataTable({
    data: logs as Record<string, unknown>[],
    columns: columns as ColumnDef<Record<string, unknown>>[],
    columnFilters,
    initialColumnVisibility: getDefaultColumnVisibility(logCategory),
    columnVisibilityStorageKey: getColumnVisibilityStorageKey(
      logCategory,
      dataScope
    ),
    pagination: tablePagination,
    enableRowSelection: false,
    onPaginationChange: handlePaginationChange,
    onColumnFiltersChange,
    manualPagination: true,
    manualFiltering: true,
    totalCount: useCursor ? undefined : data?.total || 0,
    ensurePageInRange: useCursor ? undefined : ensurePageInRange,
  })

  const isCommon = logCategory === 'common'
  let toolbar: React.ReactNode
  if (isCommon) {
    toolbar = <CommonLogsFilterBar table={table} />
  } else if (logCategory === 'video' || logCategory === 'seedance') {
    toolbar = (
      <SeedanceLogsFilterBar
        table={table}
        summary={data && 'summary' in data ? data.summary : undefined}
      />
    )
  } else if (logCategory === 'material') {
    toolbar = <MaterialLogsFilterBar table={table} />
  } else {
    toolbar = <TaskLogsFilterBar table={table} logCategory={logCategory} />
  }

  return (
    <DataTablePage
      table={table}
      compactPagination={isMobile && isCommon}
      columns={columns as ColumnDef<Record<string, unknown>>[]}
      isLoading={isLoadingData}
      isFetching={isFetching}
      emptyTitle={t('No Logs Found')}
      emptyDescription={t(
        'No usage logs available. Logs will appear here once API calls are made.'
      )}
      skeletonKeyPrefix='usage-log-skeleton'
      applyHeaderSize
      tableClassName={cn(
        '[&_[data-slot=table]]:text-[13px] [&_[data-slot=table]_td]:text-[13px] [&_[data-slot=table]_td_*]:text-[13px] [&_[data-slot=table]_th]:text-[13px] [&_[data-slot=table]_th_*]:text-[13px]'
      )}
      mobile={
        <UsageLogsMobileList
          table={table}
          isLoading={isLoadingData}
          logCategory={logCategory}
        />
      }
      cursorPagination={
        useCursor
          ? {
              currentPage: currentCursorPage,
              pageCount: cursorPageCount,
              pageSize: pagination.pageSize,
              onNext: () => goToCursorPage(currentCursorPage + 1),
              onPrevious: () => goToCursorPage(currentCursorPage - 1),
              onPageChange: goToCursorPage,
              onPageSizeChange: (pageSize) => {
                setCursorPages([''])
                setCursorPageIndex(0)
                onPaginationChange({ pageIndex: 0, pageSize })
              },
            }
          : undefined
      }
      toolbar={toolbar}
      renderRow={(row) => {
        const logType = (row.original as Record<string, unknown>).type as
          | number
          | undefined
        let tintClass =
          isCommon && logType != null ? (logTypeRowTint[logType] ?? '') : ''
        if (
          logCategory === 'material' &&
          (row.original as Record<string, unknown>).outcome === 'failure'
        ) {
          tintClass = logTypeRowTint[LOG_TYPE_ENUM.ERROR]
        }
        if (isCommon && showAdminFields) {
          const other = parseLogOther(
            ((row.original as Record<string, unknown>).other as string) ?? ''
          )
          if (other?.admin_info?.quota_saturation) {
            tintClass = quotaSaturationRowTint
          }
        }

        return (
          <DataTableRow
            key={row.id}
            row={row}
            className={cn('transition-colors', tintClass)}
            getColumnClassName={getColumnClassName}
            cellRenderColumns={table.options.columns}
          />
        )
      }}
    />
  )
}
