/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { StatusBadge } from '@/components/status-badge'
import { toIntlLocale } from '@/i18n/languages'
import { formatLogQuota, formatNumber } from '@/lib/format'

import { formatSeedanceModelPrice } from '../../lib/format'
import { taskStatusMapper } from '../../lib/mappers'
import type { SeedanceTaskLog } from '../../types'
import { DetailRow, DetailSection } from './log-detail-layout'

function formatSettlementDelta(
  value: number | undefined,
  t: (key: string) => string
): ReactNode {
  if (value == null) return '-'
  if (value > 0) {
    return (
      <span className='text-amber-600 dark:text-amber-400'>
        {t('Settlement Surcharge')}: +{formatLogQuota(value)}
      </span>
    )
  }
  if (value < 0) {
    return (
      <span className='text-emerald-600 dark:text-emerald-400'>
        {t('Settlement Refund')}: -{formatLogQuota(Math.abs(value))}
      </span>
    )
  }
  return (
    <span className='text-muted-foreground'>
      {t('Settlement Difference')}: {formatLogQuota(0)}
    </span>
  )
}

interface VideoTaskDetailsDialogProps {
  log: SeedanceTaskLog
  open: boolean
  onOpenChange: (open: boolean) => void
}

export function VideoTaskDetailsDialog(props: VideoTaskDetailsDialogProps) {
  const { i18n, t } = useTranslation()
  const status = taskStatusMapper.getVariant(props.log.status)
  const tokenLocale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const isFailure =
    props.log.status === 'FAILURE' || Boolean(props.log.fail_reason?.trim())
  const resultURL = props.log.result_url?.trim() || ''
  let outcomeSection: ReactNode = null
  if (isFailure) {
    outcomeSection = (
      <DetailSection label={t('Fail Reason')} variant='danger'>
        <div className='text-sm break-all sm:wrap-break-word'>
          {props.log.fail_reason?.trim() || '-'}
        </div>
      </DetailSection>
    )
  } else if (resultURL) {
    outcomeSection = (
      <DetailSection label={t('Result')}>
        <DetailRow
          label={t('Video Link')}
          value={
            <a
              href={resultURL}
              target='_blank'
              rel='noreferrer'
              className='text-primary break-all underline underline-offset-2'
            >
              {resultURL}
            </a>
          }
          mono
        />
      </DetailSection>
    )
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={
        <span className='flex items-center gap-2'>
          {t('Details')}
          <StatusBadge
            label={t(taskStatusMapper.getLabel(props.log.status, 'Submitting'))}
            variant={status}
            size='sm'
            copyable={false}
          />
        </span>
      }
      description={t('View the complete details for this task')}
      contentClassName='min-w-0 overflow-hidden sm:max-w-2xl'
      bodyClassName='pr-2 sm:pr-4'
    >
      <div className='space-y-3'>
        <div className='space-y-1.5'>
          <DetailRow
            label={t('Request ID')}
            value={props.log.request_id || '-'}
            mono
          />
          {!isFailure ? (
            <DetailRow
              label={t('Total Tokens')}
              value={formatNumber(props.log.total_tokens, tokenLocale)}
              mono
            />
          ) : null}
        </div>

        <DetailSection label={t('Billing Details')}>
          <DetailRow
            label={t('Model Price')}
            value={formatSeedanceModelPrice(props.log)}
            mono
          />
          <DetailRow
            label={t('Discount')}
            value={
              Number.isFinite(props.log.group_ratio)
                ? `${props.log.group_ratio}x`
                : '-'
            }
            mono
          />
          <DetailRow
            label={t('Reserved')}
            value={formatLogQuota(props.log.pre_consumed_quota)}
            mono
          />
          {props.log.actual_quota != null ? (
            <DetailRow
              label={t('Actual Charge')}
              value={formatLogQuota(props.log.actual_quota)}
              mono
            />
          ) : null}
          <DetailRow
            label={t('Settlement Difference')}
            value={formatSettlementDelta(props.log.quota_delta, t)}
            mono
          />
        </DetailSection>

        {outcomeSection}
      </div>
    </Dialog>
  )
}
