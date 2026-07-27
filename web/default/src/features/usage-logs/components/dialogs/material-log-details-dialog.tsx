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
import { AlertCircle, Check, Copy, Loader2, RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { formatTimestampToDate } from '@/lib/format'
import { cn, tryPrettyJson } from '@/lib/utils'

import { getMaterialLogDetail } from '../../api'
import type { MaterialLogDetail } from '../../types'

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

function PayloadBlock(props: {
  label: string
  value?: string
  truncated?: boolean
}) {
  const { t } = useTranslation()
  const { copiedText, copyToClipboard } = useCopyToClipboard({ notify: false })
  const payload = tryPrettyJson(props.value || '')

  return (
    <section className='min-w-0 space-y-1.5'>
      <div className='flex items-center gap-2'>
        <Label className='text-xs font-semibold'>{props.label}</Label>
        {props.truncated && (
          <StatusBadge
            label={t('Truncated')}
            variant='orange'
            size='sm'
            copyable={false}
          />
        )}
      </div>
      <div className='bg-muted/30 relative min-w-0 rounded-md border'>
        <Button
          type='button'
          variant='ghost'
          size='icon'
          className='absolute top-1.5 right-1.5 z-10 size-7'
          onClick={() => copyToClipboard(payload)}
          disabled={!payload}
          title={t('Copy to clipboard')}
          aria-label={t('Copy to clipboard')}
        >
          {copiedText === payload && payload ? (
            <Check className='size-3.5 text-emerald-600' />
          ) : (
            <Copy className='size-3.5' />
          )}
        </Button>
        <pre className='max-h-72 overflow-auto p-3 pr-11 font-mono text-xs leading-relaxed break-words whitespace-pre-wrap'>
          {payload || t('No payload recorded')}
        </pre>
      </div>
    </section>
  )
}

function MaterialLogDetails({ detail }: { detail: MaterialLogDetail }) {
  const { t } = useTranslation()
  const modeLabel =
    detail.mode === 'unified' ? t('Unified API') : t('Turbo-compatible API')
  let channelLabel = '-'
  if (detail.channel_id > 0) {
    channelLabel = detail.channel_name
      ? `#${detail.channel_id} (${detail.channel_name})`
      : `#${detail.channel_id}`
  }

  return (
    <div className='min-w-0 space-y-4'>
      <div className='bg-muted/20 min-w-0 space-y-1.5 rounded-md border p-3'>
        <DetailRow label={t('Request ID')} value={detail.request_id} mono />
        <DetailRow
          label={t('Created At')}
          value={formatTimestampToDate(detail.created_at, 'seconds')}
          mono
        />
        <DetailRow label={t('Mode')} value={modeLabel} />
        <DetailRow
          label={t('Endpoint')}
          value={`${detail.method || '-'} ${detail.path || '-'}`}
          mono
        />
        <DetailRow
          label={t('Asset ID')}
          value={detail.public_asset_id || '-'}
          mono
        />
        <DetailRow
          label={t('Status Code')}
          value={String(detail.status_code || '-')}
          mono
        />
        <DetailRow
          label={t('Duration')}
          value={`${Math.max(0, detail.duration_ms).toLocaleString()} ms`}
          mono
        />
        <DetailRow label={t('Channel')} value={channelLabel} mono />
        <DetailRow
          label={t('User')}
          value={detail.username || `#${detail.user_id}`}
        />
        <DetailRow label={t('Provider')} value={detail.provider || '-'} mono />
        {detail.error_code && (
          <DetailRow label={t('Error Code')} value={detail.error_code} mono />
        )}
        {detail.error_message && (
          <DetailRow label={t('Error Message')} value={detail.error_message} />
        )}
      </div>

      <PayloadBlock
        label={t('Request Body')}
        value={detail.request_body}
        truncated={detail.request_truncated}
      />
      <PayloadBlock
        label={t('Response Body')}
        value={detail.response_body}
        truncated={detail.response_truncated}
      />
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
      contentClassName='min-w-0 overflow-hidden sm:max-w-3xl'
      contentHeight='min(75dvh, 760px)'
      bodyClassName='pr-2 sm:pr-4'
    >
      {dialogBody}
    </Dialog>
  )
}
