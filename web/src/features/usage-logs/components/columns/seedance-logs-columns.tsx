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
import { useTranslation } from 'react-i18next'
/* eslint-disable react-refresh/only-export-components */

import { StatusBadge } from '@/components/status-badge'
import { parseTiersFromExpr } from '@/features/pricing/lib/billing-expr'
import {
  tryParsePerSecondVideoPricingConfig,
  tryParseVideoPricingConfig,
} from '@/features/pricing/lib/tier-expr'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'
import {
  formatLogQuota,
  formatTimestampToDate,
  formatTokens,
} from '@/lib/format'

import { resolveMatchedTier } from '../../lib/format'
import type { SeedanceTaskLog } from '../../types'
import { ModelBadge } from '../model-badge'
import { createDurationColumn } from './column-helpers'

function formatRatio(ratio: number) {
  if (!Number.isFinite(ratio)) return '-'
  return `${ratio.toFixed(2).replace(/\.00$/, '')}x`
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
  const deltaLabel = t('Settlement Difference')
  const deltaClass =
    delta > 0
      ? 'text-amber-600 dark:text-amber-400'
      : 'text-emerald-600 dark:text-emerald-400'
  let deltaSign = ''
  if (delta > 0) deltaSign = '+'
  if (delta < 0) deltaSign = '-'
  return (
    <div className='flex min-w-[150px] flex-col gap-0.5 text-xs leading-tight'>
      <span className='text-muted-foreground'>
        {t('Reserved')}: {pre}
      </span>
      <span className='font-semibold'>
        {t('Actual Charge')}: {actual}
      </span>
      <span className={deltaClass}>
        {deltaLabel}: {deltaSign}
        {formatLogQuota(Math.abs(delta))}
      </span>
    </div>
  )
}

export function useSeedanceLogsColumns(
  showAdminFields: boolean,
  showUserFields: boolean
): ColumnDef<SeedanceTaskLog>[] {
  const { t } = useTranslation()
  const columns: ColumnDef<SeedanceTaskLog>[] = []
  if (showUserFields) {
    columns.push({
      accessorKey: 'username',
      header: t('User'),
      cell: ({ row }) => row.original.username || '-',
    })
  }
  columns.push(
    { accessorKey: 'group', header: t('Group') },
    { accessorKey: 'token_name', header: t('Token') },
    {
      accessorKey: 'submit_time',
      header: t('Submit Time'),
      cell: ({ row }) => (
        <div className='flex flex-col text-xs'>
          <span>
            {formatTimestampToDate(row.original.submit_time, 'seconds')}
          </span>
          {row.original.finish_time ? (
            <span className='text-muted-foreground'>
              {formatTimestampToDate(row.original.finish_time, 'seconds')}
            </span>
          ) : null}
        </div>
      ),
    },
    {
      accessorKey: 'task_id',
      header: t('Task ID'),
      cell: ({ row }) => (
        <StatusBadge
          label={row.original.task_id}
          copyText={row.original.task_id}
          variant='neutral'
          size='sm'
          className='max-w-[220px] truncate font-mono'
        />
      ),
    },
    {
      accessorKey: 'status',
      header: t('Status'),
      cell: ({ row }) => {
        let variant: 'green' | 'red' | 'blue' = 'blue'
        if (row.original.status === 'SUCCESS') variant = 'green'
        if (row.original.status === 'FAILURE') variant = 'red'
        return (
          <StatusBadge
            label={row.original.status}
            variant={variant}
            size='sm'
            copyable={false}
          />
        )
      },
    },
    {
      accessorKey: 'model',
      header: t('Model'),
      cell: ({ row }) => (
        <ModelBadge modelName={row.original.model} className='max-w-[270px]' />
      ),
      size: 270,
      maxSize: 300,
    },
    {
      id: 'parameters',
      header: t('Main Parameters'),
      cell: ({ row }) => (
        <div className='flex flex-wrap gap-1'>
          {row.original.resolution ? (
            <StatusBadge
              label={row.original.resolution}
              variant='blue'
              size='sm'
              copyable={false}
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
          {row.original.input_has_video ? (
            <StatusBadge
              label={t('Video Input')}
              variant='orange'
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
      cell: ({ row }) => billingPrice(row.original),
    },
    {
      id: 'cost',
      header: t('Cost'),
      cell: ({ row }) => <CostCell log={row.original} />,
    },
    {
      id: 'discount',
      header: t('Discount'),
      cell: ({ row }) => (
        <span className='font-mono text-emerald-600 dark:text-emerald-400'>
          {formatRatio(row.original.group_ratio)}
        </span>
      ),
    },
    {
      id: 'tokens',
      header: t('Tokens'),
      cell: ({ row }) => (
        <span className='font-mono tabular-nums'>
          {formatTokens(row.original.total_tokens)}
        </span>
      ),
    },
    createDurationColumn<SeedanceTaskLog>({
      submitTimeKey: 'submit_time',
      finishTimeKey: 'finish_time',
      unit: 'seconds',
      headerLabel: t('Duration'),
      warningThresholdSec: 180,
      dangerThresholdSec: 900,
      colorTone: 'subtle',
    })
  )
  if (showAdminFields) {
    columns.push({
      accessorKey: 'channel_id',
      header: t('Channel ID'),
      cell: ({ row }) => <span>{row.original.channel_id || '-'}</span>,
    })
  }
  return columns
}
