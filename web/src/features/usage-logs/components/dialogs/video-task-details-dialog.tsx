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
import { formatLogQuota, formatTokens } from '@/lib/format'

import { formatSeedanceModelPrice } from '../../lib/format'
import { taskStatusMapper } from '../../lib/mappers'
import type { SeedanceTaskLog } from '../../types'
import { DetailRow, DetailSection } from './log-detail-layout'

function formatSeconds(value?: number): string {
  return value == null ? '-' : `${value}s`
}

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
  const { t } = useTranslation()
  const status = taskStatusMapper.getVariant(props.log.status)
  const hasUsageDetails =
    props.log.total_tokens > 0 ||
    props.log.completion_tokens > 0 ||
    props.log.usage_total_seconds != null ||
    props.log.usage_input_seconds != null ||
    props.log.usage_output_seconds != null ||
    props.log.usage_input_images != null ||
    props.log.usage_input_audio_seconds != null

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
      contentHeight='min(78dvh, 760px)'
      bodyClassName='pr-2 sm:pr-4'
    >
      <div className='space-y-3'>
        <DetailSection label={t('Request ID')}>
          <DetailRow
            label={t('Request ID')}
            value={
              props.log.request_id ? (
                <StatusBadge
                  label={props.log.request_id}
                  copyText={props.log.request_id}
                  variant='neutral'
                  size='sm'
                />
              ) : (
                '-'
              )
            }
            mono
          />
        </DetailSection>

        <DetailSection label={t('Token')}>
          <DetailRow
            label={t('Token')}
            value={props.log.token_name || '-'}
            mono
          />
          <DetailRow label={t('Group')} value={props.log.group || '-'} />
          {hasUsageDetails ? (
            <>
              {props.log.total_tokens > 0 ? (
                <DetailRow
                  label={t('Total Tokens')}
                  value={formatTokens(props.log.total_tokens)}
                  mono
                />
              ) : null}
              {props.log.completion_tokens > 0 ? (
                <DetailRow
                  label={t('Completion Tokens')}
                  value={formatTokens(props.log.completion_tokens)}
                  mono
                />
              ) : null}
              {props.log.usage_total_seconds != null ? (
                <DetailRow
                  label={t('Total')}
                  value={formatSeconds(props.log.usage_total_seconds)}
                  mono
                />
              ) : null}
              {props.log.usage_input_seconds != null ? (
                <DetailRow
                  label={t('Input')}
                  value={formatSeconds(props.log.usage_input_seconds)}
                  mono
                />
              ) : null}
              {props.log.usage_output_seconds != null ? (
                <DetailRow
                  label={t('Output')}
                  value={formatSeconds(props.log.usage_output_seconds)}
                  mono
                />
              ) : null}
              {props.log.usage_input_images != null ? (
                <DetailRow
                  label={t('Images')}
                  value={String(props.log.usage_input_images)}
                  mono
                />
              ) : null}
              {props.log.usage_input_audio_seconds != null ? (
                <DetailRow
                  label={t('Audio')}
                  value={formatSeconds(props.log.usage_input_audio_seconds)}
                  mono
                />
              ) : null}
            </>
          ) : null}
        </DetailSection>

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

        {props.log.result_url || props.log.fail_reason ? (
          <DetailSection label={t('Result')}>
            {props.log.result_url ? (
              <DetailRow
                label={t('Result')}
                value={
                  <a
                    href={props.log.result_url}
                    target='_blank'
                    rel='noreferrer'
                    className='text-primary break-all underline underline-offset-2'
                  >
                    {props.log.result_url}
                  </a>
                }
                mono
              />
            ) : null}
            {props.log.fail_reason ? (
              <DetailRow
                label={t('Fail Reason')}
                value={props.log.fail_reason}
              />
            ) : null}
          </DetailSection>
        ) : null}
      </div>
    </Dialog>
  )
}
