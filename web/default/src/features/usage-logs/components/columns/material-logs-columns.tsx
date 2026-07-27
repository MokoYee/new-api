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
import { Button } from '@/components/ui/button'
import { formatTimestampToDate } from '@/lib/format'

import type { MaterialLog } from '../../types'
import { MaterialLogDetailsDialog } from '../dialogs/material-log-details-dialog'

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
      id: 'user',
      accessorFn: (row) => row.username || row.user_id,
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('User')} />
      ),
      cell: ({ row }) => (
        <div className='flex max-w-40 min-w-0 flex-col gap-0.5'>
          <span className='truncate text-xs font-medium'>
            {row.original.username || `#${row.original.user_id}`}
          </span>
          {row.original.token_name && (
            <span className='text-muted-foreground truncate text-[11px]'>
              {row.original.token_name}
            </span>
          )}
        </div>
      ),
      meta: { label: t('User') },
    },
    {
      accessorKey: 'channel_id',
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Channel')} />
      ),
      cell: ({ row }) => {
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
      accessorKey: 'mode',
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Mode')} />
      ),
      cell: ({ row }) => {
        const isUnified = row.original.mode === 'unified'
        return (
          <div className='flex max-w-44 min-w-0 flex-col gap-0.5'>
            <StatusBadge
              label={isUnified ? t('Unified API') : t('Turbo-compatible API')}
              variant={isUnified ? 'blue' : 'violet'}
              size='sm'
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
            className='border-border/60 bg-muted/30 !text-foreground max-w-48 truncate rounded-md border px-1.5 py-0.5 font-mono'
          />
        ) : (
          <span className='text-muted-foreground/60 text-xs'>-</span>
        ),
      meta: { label: t('Request ID'), mobileTitle: true },
    },
    {
      accessorKey: 'public_asset_id',
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Asset ID')} />
      ),
      cell: ({ row }) =>
        row.original.public_asset_id ? (
          <StatusBadge
            label={row.original.public_asset_id}
            copyText={row.original.public_asset_id}
            variant='neutral'
            size='sm'
            className='border-border/60 bg-muted/30 !text-foreground max-w-44 truncate rounded-md border px-1.5 py-0.5 font-mono'
          />
        ) : (
          <span className='text-muted-foreground/60 text-xs'>-</span>
        ),
      meta: { label: t('Asset ID') },
    },
    {
      accessorKey: 'outcome',
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Outcome')} />
      ),
      cell: ({ row }) => {
        const succeeded = row.original.outcome === 'success'
        return (
          <div className='flex flex-col gap-0.5'>
            <StatusBadge
              label={succeeded ? t('Success') : t('Failed')}
              variant={succeeded ? 'green' : 'red'}
              size='sm'
              copyable={false}
              className='w-fit'
            />
            <span className='text-muted-foreground font-mono text-[11px]'>
              {row.original.status_code > 0
                ? `HTTP ${row.original.status_code}`
                : '-'}
            </span>
          </div>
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
        const requestId = row.original.request_id
        return (
          <>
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
      enableHiding: false,
      meta: { label: t('Details') },
    },
  ]
}
