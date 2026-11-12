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
import { parseTiersFromExpr } from '@/features/pricing/lib/billing-expr'
import {
  tryParsePerSecondVideoPricingConfig,
  tryParseVideoPricingConfig,
} from '@/features/pricing/lib/tier-expr'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'
import { formatLogQuota } from '@/lib/format'

import { TASK_STATUS } from '../../constants'
import { formatDuration, resolveMatchedTier } from '../../lib/format'
import { taskStatusMapper } from '../../lib/mappers'
import type { SeedanceTaskLog } from '../../types'
import { FailReasonDialog } from '../dialogs/fail-reason-dialog'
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

function billingPrice(log: SeedanceTaskLog): string {
  if ((log.model_price ?? 0) > 0) {
    return formatBillingCurrencyFromUSD(log.model_price ?? 0, {
      digitsLarge: 4,
      digitsSmall: 6,
    })
  }
  if (!log.expr_b64 || !log.matched_tier) return '-'
  try {
    const expr = new TextDecoder().decode(
      Uint8Array.from(atob(log.expr_b64), (char) => char.charCodeAt(0))
    )
    const videoConfig = tryParseVideoPricingConfig(expr)
    if (videoConfig) {
      const row =
        videoConfig.rows.find((item) => item.resolution === log.resolution) ??
        videoConfig.rows.find((item) => item.resolution === null)
      if (row) {
        const price = log.input_has_video
          ? row.withVideoUnitCost
          : row.withoutVideoUnitCost
        return formatBillingCurrencyFromUSD(price, {
          digitsLarge: 4,
          digitsSmall: 6,
        })
      }
    }
    const perSecondConfig = tryParsePerSecondVideoPricingConfig(expr)
    if (perSecondConfig) {
      const row = perSecondConfig.rows.find(
        (item) => item.resolution === log.resolution
      )
      if (row) {
        return `${formatBillingCurrencyFromUSD(row.pricePerSecond, { digitsLarge: 4, digitsSmall: 6 })}/s`
      }
    }
    const tier = resolveMatchedTier(parseTiersFromExpr(expr), log.matched_tier)
    if (!tier) return '-'
    const prices = [tier.inputPrice, tier.outputPrice]
      .map((value) => Number(value))
      .filter((value) => value > 0)
      .map((value) =>
        formatBillingCurrencyFromUSD(value, { digitsLarge: 4, digitsSmall: 6 })
      )
    return prices.length > 0 ? prices.join(' / ') : '-'
  } catch {
    return '-'
  }
}

function CostCell({ log }: { log: SeedanceTaskLog }) {
  const { t } = useTranslation()
  const pre = formatLogQuota(log.pre_consumed_quota)
  if (log.actual_quota == null) {
    return (
      <span className='text-muted-foreground'>
        {t('Reserved')}: {pre}
      </span>
    )
  }
  const actual = formatLogQuota(log.actual_quota)
  const delta = log.quota_delta || 0
  const showActualCharge =
    log.status !== TASK_STATUS.FAILURE || log.actual_quota !== 0
  let deltaLabel = t('Settlement Difference')
  let deltaClass = 'text-muted-foreground'
  let deltaSign = ''
  if (delta > 0) {
    deltaLabel = t('Settlement Surcharge')
    deltaClass = 'text-amber-600 dark:text-amber-400'
    deltaSign = '+'
  } else if (delta < 0) {
    deltaLabel = t('Settlement Refund')
    deltaClass = 'text-emerald-600 dark:text-emerald-400'
    deltaSign = '-'
  }
  return (
    <div className='flex min-w-[150px] flex-col gap-0.5 text-xs leading-tight'>
      <span className='text-muted-foreground'>
        {t('Reserved')}: {pre}
      </span>
      <span className={`text-[11px] ${deltaClass}`}>
        {deltaLabel}: {deltaSign}
        {formatLogQuota(Math.abs(delta))}
      </span>
      {showActualCharge ? (
        <span className='text-foreground text-sm font-semibold'>
          {t('Actual Charge')}: {actual}
        </span>
      ) : null}
    </div>
  )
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

  columns.push({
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
  })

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
      accessorKey: 'status',
      header: t('Status'),
      cell: function StatusCell({ row }) {
        const log = row.original
        const [dialogOpen, setDialogOpen] = useState(false)
        const statusBadge = (
          <StatusBadge
            label={t(
              taskStatusMapper.getLabel(log.status, log.status || 'Submitting')
            )}
            variant={taskStatusMapper.getVariant(log.status)}
            size='sm'
            copyable={false}
          />
        )

        if (log.status !== TASK_STATUS.FAILURE || !log.fail_reason) {
          return statusBadge
        }

        return (
          <>
            <div className='flex max-w-[160px] flex-col items-start gap-1'>
              <button
                type='button'
                onClick={() => setDialogOpen(true)}
                title={t('Click to view full error message')}
              >
                {statusBadge}
              </button>
              <button
                type='button'
                className='max-w-full truncate text-left text-xs text-red-600 underline underline-offset-2 dark:text-red-400'
                onClick={() => setDialogOpen(true)}
                title={t('Click to view full error message')}
              >
                {log.fail_reason}
              </button>
            </div>
            <FailReasonDialog
              failReason={log.fail_reason}
              open={dialogOpen}
              onOpenChange={setDialogOpen}
            />
          </>
        )
      },
      size: 150,
      maxSize: 180,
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
      id: 'model_price',
      header: t('Model Price'),
      accessorFn: (row) => row.model_price,
      cell: ({ row }) => billingPrice(row.original),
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
      id: 'tokens',
      header: t('Token Count / Usage'),
      accessorFn: (row) => row.total_tokens,
      cell: ({ row }) => {
        const log = row.original
        if (log.type === 'seedance' || log.total_tokens > 0) {
          return (
            <span className='font-mono tabular-nums'>
              {log.total_tokens > 0 ? log.total_tokens.toString() : '-'}
            </span>
          )
        }
        const parts: string[] = []
        if (log.usage_total_seconds != null) {
          parts.push(`${t('Total')} ${log.usage_total_seconds}s`)
        }
        if (log.usage_input_seconds != null && log.usage_input_seconds > 0) {
          parts.push(`${t('Input')} ${log.usage_input_seconds}s`)
        }
        if (log.usage_output_seconds != null) {
          parts.push(`${t('Output')} ${log.usage_output_seconds}s`)
        }
        if (log.usage_input_images != null && log.usage_input_images > 0) {
          parts.push(`${log.usage_input_images} ${t('Images')}`)
        }
        if (
          log.usage_input_audio_seconds != null &&
          log.usage_input_audio_seconds > 0
        ) {
          parts.push(`${t('Audio')} ${log.usage_input_audio_seconds}s`)
        }
        return parts.length > 0 ? (
          <div className='flex flex-col items-start gap-0.5 text-xs tabular-nums'>
            {parts.map((part) => (
              <span key={part}>{part}</span>
            ))}
          </div>
        ) : (
          <span className='text-muted-foreground/60'>-</span>
        )
      },
      size: 170,
      maxSize: 260,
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
  return columns
}
