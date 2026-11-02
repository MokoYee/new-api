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
import {
  AlertCircle,
  Check,
  Copy,
  ExternalLink,
  Loader2,
  RefreshCw,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import { getMaterialLogDetail } from '../../api'
import { getMaterialLogRequestId } from '../../lib/utils'
import type { MaterialLogDetail } from '../../types'
import { useUsageLogsContext } from '../usage-logs-provider'

interface MaterialLogDetailsDialogProps {
  requestId: string
  open: boolean
  onOpenChange: (open: boolean) => void
}

function DetailRow(props: {
  label: string
  value: React.ReactNode
  mono?: boolean
}) {
  return (
    <div className='grid min-w-0 grid-cols-[6rem_minmax(0,1fr)] gap-2 text-xs sm:grid-cols-[8rem_minmax(0,1fr)]'>
      <span className='text-muted-foreground'>{props.label}</span>
      <span className={cn('min-w-0 break-all', props.mono && 'font-mono')}>
        {props.value || '-'}
      </span>
    </div>
  )
}

function MaterialLogDetails({ detail }: { detail: MaterialLogDetail }) {
  const { t } = useTranslation()
  const { copiedText, copyToClipboard } = useCopyToClipboard({ notify: false })
  const { sensitiveVisible } = useUsageLogsContext()
  const tokenLabel =
    detail.token_name || (detail.token_id > 0 ? `#${detail.token_id}` : '-')
  const failureCode = [
    detail.status_code > 0 ? `status_code=${detail.status_code}` : '',
    detail.error_code,
  ]
    .filter(Boolean)
    .join(', ')
  const failureDetails =
    detail.outcome === 'failure'
      ? [failureCode, detail.error_message || t('Failed')]
          .filter(Boolean)
          .join('\n')
      : ''
  let sourceURLValue: React.ReactNode = '-'
  if (!sensitiveVisible) {
    sourceURLValue = '••••'
  } else if (detail.source_url) {
    sourceURLValue = (
      <span className='flex min-w-0 items-center gap-1.5'>
        <a
          href={detail.source_url}
          target='_blank'
          rel='noopener noreferrer'
          className='text-primary inline-flex min-w-0 flex-1 items-center gap-1 hover:underline'
          title={detail.source_url}
        >
          <span className='truncate'>{detail.source_url}</span>
          <ExternalLink className='size-3 shrink-0' aria-hidden />
        </a>
        <Button
          type='button'
          variant='ghost'
          size='sm'
          className='size-6 shrink-0 p-0'
          onClick={() => copyToClipboard(detail.source_url || '')}
          title={t('Copy to clipboard')}
          aria-label={t('Copy to clipboard')}
        >
          {copiedText === detail.source_url ? <Check /> : <Copy />}
        </Button>
      </span>
    )
  }

  return (
    <div className='min-w-0 space-y-4'>
      <div className='bg-muted/20 min-w-0 space-y-1.5 rounded-md border p-3'>
        <DetailRow label={t('Token')} value={tokenLabel} mono />
        <DetailRow label={t('Group')} value={detail.group_name || '-'} />
        <DetailRow
          label={t('Endpoint')}
          value={`${detail.method || '-'} ${detail.path || '-'}`}
          mono
        />
        <DetailRow
          label={t('Created At')}
          value={formatTimestampToDate(detail.created_at, 'seconds')}
          mono
        />
        <DetailRow
          label={t('Request ID')}
          value={getMaterialLogRequestId(detail)}
          mono
        />
        <DetailRow
          label={t('Asset ID')}
          value={detail.public_asset_id || '-'}
          mono
        />
        {detail.action === 'CreateAsset' && (
          <DetailRow
            label={t('Original Material URL')}
            value={sourceURLValue}
            mono
          />
        )}
        <DetailRow
          label={t('Response Time')}
          value={`${Math.max(0, detail.duration_ms).toLocaleString()} ms`}
          mono
        />
      </div>

      {failureDetails && (
        <div className='space-y-1.5'>
          <Label className='text-xs font-semibold'>{t('Content')}</Label>
          <div className='bg-muted/30 relative min-w-0 overflow-hidden rounded-md border p-2.5'>
            <Button
              type='button'
              variant='ghost'
              size='sm'
              className='absolute top-1.5 right-1.5 size-5 p-0'
              onClick={() => copyToClipboard(failureDetails)}
              title={t('Copy to clipboard')}
              aria-label={t('Copy to clipboard')}
            >
              {copiedText === failureDetails ? <Check /> : <Copy />}
            </Button>
            <p className='min-w-0 pr-6 text-xs leading-relaxed break-all whitespace-pre-wrap sm:wrap-break-word'>
              {failureDetails}
            </p>
          </div>
        </div>
      )}
    </div>
  )
}

export function MaterialLogDetailsDialog(props: MaterialLogDetailsDialogProps) {
  const { t } = useTranslation()
  const detailQuery = useQuery({
    queryKey: ['video-material-log-detail', props.requestId],
    enabled: props.open && Boolean(props.requestId),
    queryFn: async () => {
      const result = await getMaterialLogDetail(props.requestId)
      if (!result.success || !result.data) {
        throw new Error(result.message || t('Failed to load log details'))
      }
      return result.data
    },
  })
  let dialogBody: React.ReactNode = null
  if (detailQuery.isLoading) {
    dialogBody = (
      <div className='text-muted-foreground flex min-h-48 items-center justify-center gap-2 text-sm'>
        <Loader2 className='size-4 animate-spin' />
        {t('Loading...')}
      </div>
    )
  } else if (detailQuery.isError) {
    dialogBody = (
      <div className='flex min-h-48 flex-col items-center justify-center gap-3 text-center'>
        <AlertCircle className='text-destructive size-8' />
        <p className='text-muted-foreground max-w-md text-sm'>
          {detailQuery.error instanceof Error
            ? detailQuery.error.message
            : t('Failed to load log details')}
        </p>
        <Button
          type='button'
          variant='outline'
          onClick={() => void detailQuery.refetch()}
        >
          <RefreshCw className='size-4' />
          {t('Retry')}
        </Button>
      </div>
    )
  } else if (detailQuery.data) {
    dialogBody = <MaterialLogDetails detail={detailQuery.data} />
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={
        <div className='flex min-w-0 items-center gap-2'>
          <span>{t('Material Log Details')}</span>
          {detailQuery.data && (
            <StatusBadge
              label={
                detailQuery.data.outcome === 'success'
                  ? t('Success')
                  : t('Failed')
              }
              variant={detailQuery.data.outcome === 'success' ? 'green' : 'red'}
              size='sm'
              copyable={false}
            />
          )}
        </div>
      }
      description={t('View the complete details for this log entry')}
      descriptionClassName='sr-only'
      contentClassName='min-w-0 overflow-hidden sm:max-w-xl'
      contentHeight='auto'
      bodyClassName='pr-2 sm:pr-4'
    >
      {dialogBody}
    </Dialog>
  )
}
