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
import { isAxiosError } from 'axios'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { DataTablePage, useDataTable } from '@/components/data-table'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  getAuditLogs,
  type AuditFilters,
  type AuditLog,
  type AuditScope,
} from '../api'
import { useAuditLogColumns } from './audit-log-columns'
import { AuditLogFilterBar } from './audit-log-filter-bar'

const EMPTY_LOGS: AuditLog[] = []
type AuditTokenScope = 'all' | 'current' | 'historical'

function getDefaultAuditRange() {
  const now = new Date()
  const start = new Date(now)
  start.setHours(0, 0, 0, 0)
  const end = new Date(now)
  end.setHours(23, 59, 59, 999)
  return {
    start_timestamp: Math.floor(start.getTime() / 1000),
    end_timestamp: Math.floor(end.getTime() / 1000),
  }
}

export function AuditLogViewer(props: {
  scope: AuditScope
  accessOnly?: boolean
  currentTokenRef?: string
  // The token scope the viewer opens with and returns to on reset.
  defaultTokenScope?: 'all' | 'current'
  onAccessDenied?: () => Promise<void>
}) {
  const { t } = useTranslation()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const defaultTokenScope = props.defaultTokenScope ?? 'all'
  const [filters, setFilters] = useState<AuditFilters>(() => ({
    p: 1,
    page_size: 20,
    ...getDefaultAuditRange(),
  }))
  const [tokenScope, setTokenScope] =
    useState<AuditTokenScope>(defaultTokenScope)
  const [cursorPages, setCursorPages] = useState<string[]>([''])
  const [cursorPageIndex, setCursorPageIndex] = useState(0)
  const cursor = cursorPages[cursorPageIndex] ?? ''
  const params = { ...filters, cursor_mode: 1, cursor: cursor || undefined }
  if (props.accessOnly) params.category = 'access_token'
  if (tokenScope === 'current') params.token_ref = props.currentTokenRef
  if (tokenScope === 'historical') {
    params.exclude_token_ref = props.currentTokenRef
  }
  const canQuery =
    tokenScope === 'all' ||
    (props.currentTokenRef !== undefined &&
      (tokenScope === 'historical' || !!props.currentTokenRef))
  const invalidRange =
    filters.start_timestamp !== undefined &&
    filters.end_timestamp !== undefined &&
    filters.start_timestamp > filters.end_timestamp
  const query = useQuery({
    queryKey: ['audit', userId, props.scope, params],
    queryFn: async () =>
      requireServerSuccess(await getAuditLogs(props.scope, params)),
    enabled: canQuery && !invalidRange,
    retry: false,
  })
  const accessDenied =
    props.scope === 'all' &&
    isAxiosError(query.error) &&
    query.error.response?.status === 403
  const onAccessDenied = props.onAccessDenied
  useEffect(() => {
    if (accessDenied) void onAccessDenied?.()
  }, [accessDenied, onAccessDenied])
  const columns = useAuditLogColumns(props.accessOnly)
  const { table } = useDataTable({
    columns,
    data:
      canQuery && !query.isError
        ? (query.data?.items ?? EMPTY_LOGS)
        : EMPTY_LOGS,
    getRowId: (entry) => entry.event_id,
    pagination: {
      pageIndex: cursorPageIndex,
      pageSize: filters.page_size,
    },
    onPaginationChange: (updater) => {
      if (query.isFetching || query.isError || invalidRange || !canQuery) return
      setFilters((previous) => {
        const current = {
          pageIndex: cursorPageIndex,
          pageSize: previous.page_size,
        }
        const next = typeof updater === 'function' ? updater(current) : updater
        if (next.pageSize !== previous.page_size) {
          setCursorPages([''])
          setCursorPageIndex(0)
        }
        return { ...previous, p: 1, page_size: next.pageSize }
      })
    },
    enableRowSelection: false,
    enableSorting: false,
    manualFiltering: true,
    manualPagination: true,
  })
  const update = (patch: Partial<AuditFilters>) => {
    setCursorPages([''])
    setCursorPageIndex(0)
    setFilters((previous) => ({ ...previous, ...patch, p: 1 }))
  }

  const nextCursor = query.data?.next_cursor ?? ''
  const hasMore = query.data?.has_more === true
  const canLoadNextCursor = hasMore && !query.isFetching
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

  return (
    <div className='flex h-full min-h-0 flex-col'>
      <DataTablePage
        table={table}
        columns={columns}
        isLoading={query.isPending && canQuery && !invalidRange}
        isFetching={query.isFetching}
        emptyTitle={
          query.isError ? t('Failed to load audit records') : t('No records')
        }
        hideMobile={props.accessOnly}
        paginationInFooter={!props.accessOnly}
        className='h-auto min-h-0 flex-1'
        applyHeaderSize
        getColumnClassName={() => 'py-2'}
        tableClassName='[&_[data-slot=table]]:text-[13px] [&_[data-slot=table]_td]:text-[13px] [&_[data-slot=table]_td_*]:text-[13px] [&_[data-slot=table]_th]:text-[13px] [&_[data-slot=table]_th_*]:text-[13px]'
        toolbar={
          <div className='shrink-0 space-y-2'>
            <AuditLogFilterBar
              table={table}
              filters={filters}
              onChange={update}
              scope={props.scope}
              accessOnly={props.accessOnly}
              tokenScope={tokenScope}
              defaultTokenScope={defaultTokenScope}
              currentTokenRef={props.currentTokenRef}
              onTokenScopeChange={(value) => {
                if (
                  value !== 'all' &&
                  value !== 'current' &&
                  value !== 'historical'
                ) {
                  return
                }
                setTokenScope(value)
                update({})
              }}
              isFetching={query.isFetching}
              onSearch={() => {
                if (!invalidRange && canQuery) void query.refetch()
              }}
              onReset={() => {
                setTokenScope(defaultTokenScope)
                setCursorPages([''])
                setCursorPageIndex(0)
                setFilters({
                  p: 1,
                  page_size: filters.page_size,
                  ...getDefaultAuditRange(),
                })
              }}
            />
            {invalidRange && (
              <Alert variant='destructive'>
                <AlertDescription>
                  {t('End time must be after start time')}
                </AlertDescription>
              </Alert>
            )}
            {query.isError && (
              <Alert variant='destructive'>
                <AlertDescription className='flex items-center justify-between gap-2'>
                  <span>{t('Failed to load audit records')}</span>
                  <Button
                    size='sm'
                    variant='outline'
                    onClick={() => void query.refetch()}
                  >
                    {t('Retry')}
                  </Button>
                </AlertDescription>
              </Alert>
            )}
          </div>
        }
        cursorPagination={{
          currentPage: currentCursorPage,
          pageCount: cursorPageCount,
          pageSize: filters.page_size,
          onNext: () => goToCursorPage(currentCursorPage + 1),
          onPrevious: () => goToCursorPage(currentCursorPage - 1),
          onPageChange: goToCursorPage,
          onPageSizeChange: (pageSize) => update({ page_size: pageSize }),
        }}
      />
    </div>
  )
}
