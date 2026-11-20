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
import dayjs from 'dayjs'
import { KeyRound } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
/* eslint-disable react-refresh/only-export-components */

import { StatusBadge } from '@/components/status-badge'
import { formatLogQuota } from '@/lib/format'

import { formatDuration } from '../../lib/format'
import { taskStatusMapper } from '../../lib/mappers'
import type { SeedanceTaskLog } from '../../types'
import { VideoTaskDetailsDialog } from '../dialogs/video-task-details-dialog'
import { ModelBadge } from '../model-badge'
import { useUsageLogsContext } from '../usage-logs-provider'
import { createChannelColumn } from './column-helpers'

function formatRatio(ratio: number) {
  if (!Number.isFinite(ratio)) return '-'
  return `${ratio.toFixed(2).replace(/\.00$/, '')}x`
}

function formatSeedanceTime(timestamp?: number): string {
  if (!timestamp) return '-'
  return dayjs(timestamp * 1000).format('YYYY/M/D HH:mm:ss')
}

function formatCompactDuration(durationSec: number): string {
  const totalSeconds = Math.max(0, Math.round(durationSec))
  const seconds = totalSeconds % 60
  const totalMinutes = Math.floor(totalSeconds / 60)
  if (totalMinutes === 0) return `${seconds}s`

  const minutes = totalMinutes % 60
  const hours = Math.floor(totalMinutes / 60)
  if (hours === 0) return `${totalMinutes}m${String(seconds).padStart(2, '0')}s`
  return `${hours}h${String(minutes).padStart(2, '0')}m${String(seconds).padStart(2, '0')}s`
}

function CostCell({ log }: { log: SeedanceTaskLog }) {
  if (log.actual_quota == null) {
    return <span className='text-muted-foreground'>-</span>
  }
  return (
    <span className='font-mono text-sm font-semibold'>
      {formatLogQuota(log.actual_quota)}
    </span>
  )
}

export type SeedanceDetailsPreview = {
  text: string
  kind: 'result' | 'failure' | 'status'
}

export function getSeedanceDetailsPreview(
  log: Pick<SeedanceTaskLog, 'result_url' | 'fail_reason' | 'status'>,
  statusLabel: string,
  resultLabel: string
): SeedanceDetailsPreview {
  if (log.fail_reason?.trim()) {
    return { text: log.fail_reason.trim(), kind: 'failure' }
  }
  if (log.status === 'SUCCESS' && log.result_url?.trim()) {
    return { text: resultLabel, kind: 'result' }
  }
  return { text: statusLabel, kind: 'status' }
}

export function useSeedanceLogsColumns(
  showAdminFields: boolean,
  showUserFields: boolean
): ColumnDef<SeedanceTaskLog>[] {
  const { t } = useTranslation()
  const { seedanceInternalDetailsVisible } = useUsageLogsContext()
  const columns: ColumnDef<SeedanceTaskLog>[] = []

  if (showAdminFields && showUserFields) {
    columns.push({
      id: 'username',
      accessorKey: 'username',
      header: t('User'),
      cell: ({ row }) => row.original.username || '-',
    })
  }

  if (showAdminFields && seedanceInternalDetailsVisible) {
    columns.push({
      ...createChannelColumn<SeedanceTaskLog>({ headerLabel: t('Channel') }),
      size: 150,
      maxSize: 190,
    })
  }

  columns.push(
    {
      accessorKey: 'submit_time',
      header: t('Submit Time'),
      cell: ({ row }) => {
        const log = row.original
        return (
          <div className='flex min-w-[170px] flex-col gap-0.5 font-mono text-xs tabular-nums'>
            <span className='truncate'>
              {formatSeedanceTime(log.submit_time)}
            </span>
            <span className='text-muted-foreground/70 truncate'>
              {log.finish_time
                ? `→ ${formatSeedanceTime(log.finish_time)}`
                : '→ -'}
            </span>
          </div>
        )
      },
      size: 185,
      maxSize: 210,
    },
    {
      id: 'duration',
      header: t('Execution Time'),
      cell: ({ row }) => {
        const duration = formatDuration(
          row.original.submit_time,
          row.original.finish_time,
          'seconds'
        )
        if (!duration) {
          return <span className='text-muted-foreground/60'>-</span>
        }
        return (
          <span className='font-mono text-xs tabular-nums'>
            {formatCompactDuration(duration.durationSec)}
          </span>
        )
      },
      size: 100,
      maxSize: 120,
    }
  )

  if (showUserFields && !showAdminFields) {
    columns.push({
      id: 'username',
      accessorKey: 'username',
      header: t('User'),
      cell: ({ row }) => row.original.username || '-',
    })
  }
  columns.push(
    {
      accessorKey: 'token_name',
      header: `${t('Token')}/${t('Group')}`,
      cell: function TokenCell({ row }) {
        const { sensitiveVisible } = useUsageLogsContext()
        const log = row.original
        const tokenName = log.token_name || '-'
        const displayName = sensitiveVisible ? tokenName : '••••'

        return (
          <div className='flex max-w-[200px] flex-col items-start gap-0.5'>
            <StatusBadge
              label={displayName}
              icon={KeyRound}
              copyText={sensitiveVisible ? tokenName : undefined}
              size='sm'
              className='border-border/60 bg-muted/30 !text-foreground h-6 max-w-full gap-1.5 rounded-md border px-2 py-0.5 [font-family:var(--font-body)]'
            />
            <span className='block max-w-full truncate text-xs leading-none'>
              {log.group ? (
                <span className='text-muted-foreground/70'>
                  {sensitiveVisible ? log.group : '••••'}
                </span>
              ) : null}
            </span>
          </div>
        )
      },
      size: 170,
      maxSize: 210,
    },
    {
      accessorKey: 'task_id',
      header: t('Task ID'),
      cell: function TaskIdCell({ row }) {
        const log = row.original
        return (
          <div className='flex w-full max-w-full min-w-0 flex-col items-start gap-1 overflow-hidden'>
            <StatusBadge
              label={log.task_id || '-'}
              copyText={log.task_id}
              variant='neutral'
              type='text'
              size='sm'
              className='!text-foreground max-w-full min-w-0 overflow-hidden font-mono'
            />
            {showAdminFields &&
            seedanceInternalDetailsVisible &&
            log.upstream_task_id ? (
              <StatusBadge
                label={log.upstream_task_id}
                copyText={log.upstream_task_id}
                variant='amber'
                size='sm'
                className='max-w-full min-w-0 overflow-hidden rounded-full border border-amber-500/80 !text-amber-600 dark:!text-amber-400'
              />
            ) : null}
          </div>
        )
      },
      minSize: 240,
      size: 330,
      maxSize: 380,
    },
    {
      accessorKey: 'model',
      header: t('Model'),
      cell: ({ row }) => (
        <div className='flex w-fit flex-col gap-0.5'>
          <ModelBadge modelName={row.original.model} />
        </div>
      ),
      meta: { mobileTitle: true },
    },
    {
      accessorKey: 'type',
      header: t('Video Type'),
      cell: ({ row }) => {
        const labels: Record<string, string> = {
          seedance: t('Seedance'),
          wan: t('Wan'),
          minimax: t('MiniMax'),
        }
        return (
          <StatusBadge
            label={labels[row.original.type || ''] || '-'}
            size='sm'
            copyable={false}
          />
        )
      },
      size: 120,
      maxSize: 140,
    },
    {
      id: 'parameters',
      header: t('Main Parameters'),
      cell: ({ row }) => (
        <div className='flex flex-col items-start gap-1'>
          {row.original.resolution ? (
            <StatusBadge
              label={row.original.resolution}
              variant='blue'
              size='sm'
              copyable={false}
            />
          ) : null}
          {row.original.input_has_video ? (
            <StatusBadge
              label={t('Video Input')}
              variant='orange'
              size='sm'
              copyable={false}
              className='border border-amber-500/60 !text-amber-600 dark:!text-amber-400'
            />
          ) : null}
          {row.original.duration ? (
            <StatusBadge
              label={`${row.original.duration}s`}
              variant='neutral'
              size='sm'
              copyable={false}
            />
          ) : null}
        </div>
      ),
    },
    {
      id: 'cost',
      header: t('Cost'),
      accessorFn: (row) => row.actual_quota,
      cell: ({ row }) => <CostCell log={row.original} />,
    },
    {
      id: 'discount',
      header: t('Discount'),
      accessorFn: (row) => row.group_ratio,
      cell: ({ row }) => (
        <span className='font-mono text-emerald-600 dark:text-emerald-400'>
          {formatRatio(row.original.group_ratio)}
        </span>
      ),
      size: 70,
      maxSize: 85,
    },
    {
      id: 'details',
      header: t('Details'),
      cell: function DetailsCell({ row }) {
        const log = row.original
        const [dialogOpen, setDialogOpen] = useState(false)

        const statusLabel = t(
          taskStatusMapper.getLabel(log.status, log.status || 'Submitting')
        )
        const preview = getSeedanceDetailsPreview(
          log,
          statusLabel,
          t('Click to preview video')
        )
        let previewClass = 'text-muted-foreground'
        if (preview.kind === 'failure') {
          previewClass = 'text-red-600 dark:text-red-400'
        } else if (preview.kind === 'result') {
          previewClass = 'text-foreground'
        }

        return (
          <>
            <button
              type='button'
              className='group flex max-w-[200px] items-center gap-1 text-left text-xs'
              onClick={() => setDialogOpen(true)}
              title={t('Click to view full details')}
            >
              <span
                className={`truncate leading-snug group-hover:underline ${previewClass}`}
              >
                {preview.text}
              </span>
            </button>
            <VideoTaskDetailsDialog
              log={log}
              open={dialogOpen}
              onOpenChange={setDialogOpen}
            />
          </>
        )
      },
      size: 200,
      maxSize: 220,
    }
  )
  return columns
}
