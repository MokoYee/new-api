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
import { Music } from 'lucide-react'
/* eslint-disable react-refresh/only-export-components */
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import { getUserAvatarFallback, getUserAvatarStyle } from '@/lib/avatar'
import { formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import { TASK_ACTIONS, TASK_STATUS } from '../../constants'
import { taskActionMapper, taskStatusMapper } from '../../lib/mappers'
import type { TaskLog } from '../../types'
import {
  AudioPreviewDialog,
  type AudioClip,
} from '../dialogs/audio-preview-dialog'
import { FailReasonDialog } from '../dialogs/fail-reason-dialog'
import { ModelBadge } from '../model-badge'
import { PluginAuthorLink } from '../plugin-author-link'
import { TaskArtifactsCell } from '../task-artifacts'
import { TaskCostDisplay } from '../task-cost-display'
import { useUsageLogsContext } from '../usage-logs-provider'
import {
  createDurationColumn,
  createChannelColumn,
  createProgressColumn,
  getVideoTaskDurationThresholds,
} from './column-helpers'

function parseTaskData(data: unknown): unknown[] {
  if (Array.isArray(data)) return data
  if (typeof data === 'string') {
    try {
      const parsed = JSON.parse(data)
      return Array.isArray(parsed) ? parsed : []
    } catch {
      return []
    }
  }
  return []
}

export function resolveTaskVideoPreviewURL(log: TaskLog): string | undefined {
  const resultUrl = log.result_url?.trim() || ''
  const isSafeResultUrl =
    /^https?:\/\//i.test(resultUrl) ||
    (resultUrl.startsWith('/') && !resultUrl.startsWith('//'))
  const supportsDirectResultURL =
    log.platform === 'seedance' || log.platform === 'wan'
  if (supportsDirectResultURL && isSafeResultUrl) {
    return resultUrl
  }
  if (log.fail_reason?.startsWith('http')) {
    return `/v1/videos/${log.task_id}/content`
  }
  return undefined
}

function AudioPreviewCell({ log }: { log: TaskLog }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const clips = useMemo(() => {
    const data = parseTaskData(log.data)
    return data.filter(
      (item) =>
        item &&
        typeof item === 'object' &&
        (item as Record<string, unknown>).audio_url
    )
  }, [log.data])

  if (clips.length === 0) return null

  return (
    <>
      <button
        type='button'
        className='group flex items-center gap-1 text-left text-xs'
        onClick={() => setOpen(true)}
      >
        <Music className='text-muted-foreground size-3' />
        <span className='text-foreground leading-snug group-hover:underline'>
          {t('Click to preview audio')}
        </span>
      </button>
      <AudioPreviewDialog
        open={open}
        onOpenChange={setOpen}
        clips={clips as AudioClip[]}
      />
    </>
  )
}

export function useTaskLogsColumns(
  showAdminFields: boolean,
  showUserFields: boolean = showAdminFields
): ColumnDef<TaskLog>[] {
  const { t } = useTranslation()
  const columns: ColumnDef<TaskLog>[] = [
    {
      accessorKey: 'submit_time',
      header: t('Submit Time'),
      cell: ({ row }) => {
        const log = row.original
        const submitTime = row.getValue('submit_time') as number

        return (
          <div className='flex min-w-0 flex-col gap-0.5'>
            <span className='truncate font-mono text-xs tabular-nums'>
              {formatTimestampToDate(submitTime, 'seconds')}
            </span>
            {log.finish_time ? (
              <span className='text-muted-foreground/60 truncate font-mono text-[11px] tabular-nums'>
                {formatTimestampToDate(log.finish_time, 'seconds')}
              </span>
            ) : (
              <span className='text-muted-foreground/50 text-[11px]'>-</span>
            )}
          </div>
        )
      },
      size: 180,
    },
  ]

  if (showAdminFields) {
    columns.push(createChannelColumn<TaskLog>({ headerLabel: t('Channel') }))
  }

  if (showUserFields) {
    columns.push({
      id: 'user',
      header: t('User'),
      accessorFn: (row) => row.username || row.user_id,
      cell: function UserCell({ row }) {
        const { sensitiveVisible, setSelectedUserId, setUserInfoDialogOpen } =
          useUsageLogsContext()
        const log = row.original
        const displayName = log.username || String(log.user_id || '?')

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
            <span className='text-muted-foreground truncate text-sm hover:underline'>
              {sensitiveVisible ? displayName : '••••'}
            </span>
          </>
        )

        if (!showAdminFields) {
          return <div className='flex items-center gap-1.5'>{content}</div>
        }

        return (
          <button
            type='button'
            className='flex items-center gap-1.5 text-left'
            onClick={(e) => {
              e.stopPropagation()
              setSelectedUserId(log.user_id)
              setUserInfoDialogOpen(true)
            }}
          >
            {content}
          </button>
        )
      },
    })
  }

  if (showAdminFields) {
    columns.push({
      id: 'plugin',
      header: t('Plugin'),
      accessorFn: (row) => row.admin_info?.task_plugin?.key ?? '',
      cell: ({ row }) => {
        const plugin = row.original.admin_info?.task_plugin
        if (!plugin) {
          return <span className='text-muted-foreground/60 text-xs'>-</span>
        }
        return (
          <div className='flex max-w-[170px] flex-col gap-0.5'>
            <span className='truncate text-xs font-medium'>
              {plugin.name || plugin.key}
            </span>
            <span className='text-muted-foreground truncate font-mono text-[11px]'>
              {plugin.key}
              {plugin.version ? ` @ ${plugin.version}` : ''}
            </span>
            {plugin.author ? (
              <PluginAuthorLink
                author={plugin.author}
                showUrl
                className='text-muted-foreground text-[11px]'
              />
            ) : null}
          </div>
        )
      },
    })
  }

  columns.push(
    {
      accessorKey: 'model',
      header: t('Model'),
      cell: ({ row }) => {
        const modelName = row.getValue('model') as string
        if (!modelName) {
          return <span className='text-muted-foreground/60 text-xs'>-</span>
        }
        return (
          <div className='flex max-w-[280px] min-w-0 overflow-hidden'>
            <ModelBadge modelName={modelName} className='max-w-full min-w-0' />
          </div>
        )
      },
      size: 250,
      maxSize: 280,
    },
    {
      accessorKey: 'request_id',
      header: t('Request ID'),
      cell: ({ row }) => {
        const requestId = row.getValue('request_id') as string
        if (!requestId) {
          return <span className='text-muted-foreground/60 text-xs'>-</span>
        }
        return (
          <StatusBadge
            label={requestId}
            copyText={requestId}
            variant='neutral'
            size='sm'
            className='border-border/60 bg-muted/30 !text-foreground max-w-none rounded-md border px-1.5 py-0.5 font-mono'
          />
        )
      },
      minSize: 300,
      size: 330,
      maxSize: 420,
    },
    {
      accessorKey: 'task_id',
      header: t('Task ID'),
      cell: ({ row }) => {
        const log = row.original
        const taskId = row.getValue('task_id') as string
        if (!taskId) {
          return <span className='text-muted-foreground/60 text-xs'>-</span>
        }
        let platformLabel = log.platform
        if (log.platform === 'seedance') {
          platformLabel = 'Seedance'
        } else if (log.platform === 'wan') {
          platformLabel = 'Wan'
        }
        return (
          <div className='flex min-w-[320px] flex-col items-start gap-1'>
            <StatusBadge
              label={taskId}
              copyText={taskId}
              variant='neutral'
              size='sm'
              className='border-border/60 bg-muted/30 !text-foreground max-w-none rounded-md border px-1.5 py-0.5 font-mono'
            />
            {showAdminFields && log.upstream_task_id ? (
              <div className='flex max-w-full min-w-0 items-center gap-1'>
                <StatusBadge
                  label={t('Upstream')}
                  variant='blue'
                  size='sm'
                  copyable={false}
                  className='shrink-0 rounded-md'
                />
                <StatusBadge
                  label={log.upstream_task_id}
                  copyText={log.upstream_task_id}
                  variant='neutral'
                  size='sm'
                  className='border-border/60 bg-muted/30 !text-foreground max-w-none rounded-md border px-1.5 py-0.5 font-mono'
                />
              </div>
            ) : null}
            <span className='text-muted-foreground/60 truncate text-[11px]'>
              {t(platformLabel)} · {t(taskActionMapper.getLabel(log.action))}
            </span>
          </div>
        )
      },
      minSize: 320,
      size: 350,
      maxSize: 440,
      meta: { mobileTitle: true },
    }
  )

  columns.push(
    {
      accessorKey: 'quota',
      header: t('Cost'),
      cell: ({ row }) => (
        <TaskCostDisplay
          quota={row.getValue('quota') as number}
          status={row.original.status}
        />
      ),
    },
    createDurationColumn<TaskLog>({
      submitTimeKey: 'submit_time',
      finishTimeKey: 'finish_time',
      unit: 'seconds',
      headerLabel: t('Duration'),
      warningThresholdSec: 300,
      dangerThresholdSec: 900,
      resolveThresholds: (log) => getVideoTaskDurationThresholds(log.duration),
      colorTone: 'subtle',
    }),
    {
      accessorKey: 'status',
      header: t('Status'),
      cell: ({ row }) => {
        const status = row.getValue('status') as string
        return (
          <StatusBadge
            label={t(taskStatusMapper.getLabel(status, status || 'Submitting'))}
            variant={taskStatusMapper.getVariant(status)}
            size='sm'
            copyable={false}
            className='-ml-1.5'
          />
        )
      },
    },
    createProgressColumn<TaskLog>({ headerLabel: t('Progress') }),
    {
      id: 'artifacts',
      header: t('Artifacts'),
      cell: ({ row }) => (
        <TaskArtifactsCell key={row.original.task_id} log={row.original} />
      ),
      size: 120,
      maxSize: 140,
    },
    {
      accessorKey: 'fail_reason',
      header: t('Details'),
      cell: function DetailsCell({ row }) {
        const log = row.original
        const failReason = row.getValue('fail_reason') as string
        const status = log.status
        const [dialogOpen, setDialogOpen] = useState(false)

        const isSunoSuccess =
          log.platform === 'suno' && status === TASK_STATUS.SUCCESS
        if (isSunoSuccess) {
          const data = parseTaskData(log.data)
          if (
            data.some(
              (c) =>
                c &&
                typeof c === 'object' &&
                (c as Record<string, unknown>).audio_url
            )
          ) {
            return <AudioPreviewCell log={log} />
          }
        }

        const isVideoTask =
          log.action === TASK_ACTIONS.GENERATE ||
          log.action === TASK_ACTIONS.TEXT_GENERATE ||
          log.action === TASK_ACTIONS.FIRST_TAIL_GENERATE ||
          log.action === TASK_ACTIONS.REFERENCE_GENERATE ||
          log.action === TASK_ACTIONS.REMIX_GENERATE
        const isSuccess = status === TASK_STATUS.SUCCESS
        const videoUrl = resolveTaskVideoPreviewURL(log)

        if (isSuccess && isVideoTask && videoUrl) {
          return (
            <a
              href={videoUrl}
              target='_blank'
              rel='noopener noreferrer'
              className='text-foreground text-xs hover:underline'
            >
              {t('Click to preview video')}
            </a>
          )
        }

        if (!failReason) {
          return <span className='text-muted-foreground/60 text-xs'>-</span>
        }

        return (
          <>
            <button
              type='button'
              className='group flex max-w-[200px] items-center gap-1 text-left text-xs'
              onClick={() => setDialogOpen(true)}
              title={t('Click to view full error message')}
            >
              <span className='truncate leading-snug text-red-600 group-hover:underline dark:text-red-400'>
                {failReason}
              </span>
            </button>
            <FailReasonDialog
              failReason={failReason}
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
