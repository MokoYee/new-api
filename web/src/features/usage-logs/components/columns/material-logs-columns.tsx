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
import type { ColumnDef } from '@tanstack/react-table'
import { Eye } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { DataTableColumnHeader } from '@/components/data-table'
import { StatusBadge } from '@/components/status-badge'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { getUserAvatarFallback, getUserAvatarStyle } from '@/lib/avatar'
import { formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import type { MaterialLog } from '../../types'
import { MaterialLogDetailsDialog } from '../dialogs/material-log-details-dialog'
import { useUsageLogsContext } from '../usage-logs-provider'

function formatDuration(durationMs: number): string {
  const normalized = Math.max(0, durationMs || 0)
  if (normalized < 1000) return `${normalized} ms`
  return `${(normalized / 1000).toFixed(1)} s`
}

export function useMaterialLogsColumns(): ColumnDef<MaterialLog>[] {
  const { t } = useTranslation()

  return [
    {
      accessorKey: 'created_at',
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Created At')} />
      ),
      cell: ({ row }) => (
        <span className='font-mono text-xs tabular-nums'>
          {formatTimestampToDate(row.original.created_at, 'seconds')}
        </span>
      ),
      size: 170,
      meta: { label: t('Created At') },
    },
    {
      accessorKey: 'channel_id',
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Channel')} />
      ),
      cell: function ChannelCell({ row }) {
        const { sensitiveVisible } = useUsageLogsContext()

        if (!sensitiveVisible) {
          return <span className='text-muted-foreground text-sm'>••••</span>
        }
        if (row.original.channel_id <= 0) {
          return <span className='text-muted-foreground/60 text-xs'>-</span>
        }
        return (
          <div className='flex max-w-40 min-w-0 flex-col gap-0.5'>
            <StatusBadge
              label={`#${row.original.channel_id}`}
              autoColor={String(row.original.channel_id)}
              copyText={String(row.original.channel_id)}
              size='sm'
              showDot={false}
              className='w-fit font-mono'
            />
            {row.original.channel_name && (
              <span className='text-muted-foreground truncate text-[11px]'>
                {row.original.channel_name}
              </span>
            )}
          </div>
        )
      },
      meta: { label: t('Channel') },
    },
    {
      id: 'user',
      accessorFn: (row) => row.username || row.user_id,
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('User')} />
      ),
      cell: function UserCell({ row }) {
        const { sensitiveVisible, setSelectedUserId, setUserInfoDialogOpen } =
          useUsageLogsContext()
        const log = row.original
        const displayName = log.username || String(log.user_id || '?')

        return (
          <button
            type='button'
            className='flex min-w-0 items-center gap-1.5 text-left'
            onClick={(event) => {
              event.stopPropagation()
              setSelectedUserId(log.user_id)
              setUserInfoDialogOpen(true)
            }}
          >
            <Avatar className='ring-border/60 size-6 shrink-0 ring-1'>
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
            <span className='text-muted-foreground max-w-32 truncate text-sm hover:underline'>
              {sensitiveVisible ? displayName : '••••'}
            </span>
          </button>
        )
      },
      meta: { label: t('User') },
    },
    {
      accessorKey: 'mode',
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Mode')} />
      ),
      cell: function ModeCell({ row }) {
        const { sensitiveVisible } = useUsageLogsContext()

        if (!sensitiveVisible) {
          return <span className='text-muted-foreground text-sm'>••••</span>
        }
        const isUnified = row.original.mode === 'unified'
        return (
          <div className='flex max-w-44 min-w-0 flex-col gap-0.5'>
            <StatusBadge
              label={isUnified ? t('Unified API') : t('Turbo-compatible API')}
              variant={isUnified ? 'blue' : 'violet'}
              size='sm'
              type='text'
              copyable={false}
              className='w-fit'
            />
            <span className='text-muted-foreground truncate text-[11px]'>
              {row.original.provider || row.original.action || '-'}
            </span>
          </div>
        )
      },
      meta: { label: t('Mode') },
    },
    {
      accessorKey: 'request_id',
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Request ID')} />
      ),
      cell: ({ row }) =>
        row.original.request_id ? (
          <StatusBadge
            label={row.original.request_id}
            copyText={row.original.request_id}
            variant='neutral'
            size='sm'
            className='border-border/60 bg-muted/30 !text-foreground rounded-md border px-1.5 py-0.5 font-mono'
          >
            <span className='leading-normal whitespace-nowrap'>
              {row.original.request_id}
            </span>
          </StatusBadge>
        ) : (
          <span className='text-muted-foreground/60 text-xs'>-</span>
        ),
      size: 360,
      minSize: 360,
      meta: { label: t('Request ID'), mobileTitle: true },
    },
    {
      accessorKey: 'action',
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Action')} />
      ),
      cell: ({ row }) =>
        row.original.action ? (
          <StatusBadge
            label={row.original.action}
            copyText={row.original.action}
            variant='neutral'
            size='sm'
            className='border-border/60 bg-muted/30 !text-foreground max-w-36 truncate rounded-md border px-1.5 py-0.5 font-mono'
          />
        ) : (
          <span className='text-muted-foreground/60 text-xs'>-</span>
        ),
      meta: { label: t('Action') },
    },
    {
      accessorKey: 'outcome',
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Outcome')} />
      ),
      cell: ({ row }) => {
        const succeeded = row.original.outcome === 'success'
        return (
          <StatusBadge
            label={succeeded ? t('Success') : t('Failed')}
            variant={succeeded ? 'green' : 'red'}
            size='sm'
            copyable={false}
            className='w-fit'
          />
        )
      },
      meta: { label: t('Outcome') },
    },
    {
      accessorKey: 'duration_ms',
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Duration')} />
      ),
      cell: ({ row }) => (
        <span className='font-mono text-xs tabular-nums'>
          {formatDuration(row.original.duration_ms)}
        </span>
      ),
      meta: { label: t('Duration') },
    },
    {
      id: 'details',
      header: t('Details'),
      cell: function DetailsCell({ row }) {
        const [open, setOpen] = useState(false)
        const log = row.original
        const requestId = log.request_id
        const failed = log.outcome === 'failure'
        const errorMessage = log.error_message || log.error_code || t('Failed')
        return (
          <>
            {failed ? (
              <button
                type='button'
                className='group flex max-w-[200px] items-center gap-1 text-left text-xs'
                onClick={() => setOpen(true)}
                disabled={!requestId}
                title={t('Click to view full error message')}
              >
                <span className='truncate leading-snug text-red-600 group-hover:underline dark:text-red-400'>
                  {errorMessage}
                </span>
              </button>
            ) : (
              <Button
                type='button'
                variant='ghost'
                size='sm'
                className='h-7 gap-1.5 px-2 text-xs'
                onClick={() => setOpen(true)}
                disabled={!requestId}
              >
                <Eye className='size-3.5' />
                {t('View')}
              </Button>
            )}
            {requestId && (
              <MaterialLogDetailsDialog
                requestId={requestId}
                open={open}
                onOpenChange={setOpen}
              />
            )}
          </>
        )
      },
      size: 200,
      maxSize: 220,
      enableHiding: false,
      meta: { label: t('Details') },
    },
  ]
}
