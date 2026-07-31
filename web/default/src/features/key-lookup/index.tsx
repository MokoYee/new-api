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
import {
  ChevronLeft,
  ChevronRight,
  CheckCircle2,
  Eye,
  EyeOff,
  KeyRound,
  Search,
} from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { PublicLayout } from '@/components/layout'
import { PageTransition } from '@/components/page-transition'
import { StatusBadge, type StatusBadgeProps } from '@/components/status-badge'
import { Turnstile } from '@/components/turnstile'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from '@/components/ui/empty'
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from '@/components/ui/input-group'
import { Spinner } from '@/components/ui/spinner'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { ModelBadge } from '@/features/usage-logs/components/model-badge'
import {
  StreamTpsCell,
  TimingMetricsCell,
} from '@/features/usage-logs/components/timing-metrics-cell'
import { isTimingLogType } from '@/features/usage-logs/lib/utils'
import { useStatus } from '@/hooks/use-status'
import {
  formatLogQuota,
  formatTimestampToDate,
  formatTokens,
} from '@/lib/format'
import { cn, getPageNumbers } from '@/lib/utils'

import { queryKeyUsage } from './api'
import { PricingCell } from './pricing-cell'
import type { KeyLookupData, KeyLookupLog } from './types'

const PAGE_SIZE = 10
const LOG_TYPE_CONSUME = 2
const LOG_TYPE_ERROR = 5
const LOG_TYPE_REFUND = 6

function statusLabel(status: number, t: (key: string) => string) {
  switch (status) {
    case 1:
      return t('Enabled')
    case 2:
      return t('Disabled')
    case 3:
      return t('Expired')
    case 4:
      return t('Exhausted')
    default:
      return t('Unknown')
  }
}

function statusClassName(status: number) {
  switch (status) {
    case 1:
      return 'border-emerald-500/25 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
    case 2:
    case 3:
    case 4:
      return 'border-amber-500/25 bg-amber-500/10 text-amber-700 dark:text-amber-300'
    default:
      return 'border-border bg-muted text-muted-foreground'
  }
}

function getCacheReadTokens(log: KeyLookupLog) {
  return log.cache_tokens || 0
}

function getCacheWriteTokens(log: KeyLookupLog) {
  if (
    (log.cache_write_5m_tokens || 0) > 0 ||
    (log.cache_write_1h_tokens || 0) > 0
  ) {
    return (log.cache_write_5m_tokens || 0) + (log.cache_write_1h_tokens || 0)
  }
  return log.cache_write_tokens || 0
}

function getLogTypeMeta(type: number, t: (key: string) => string) {
  switch (type) {
    case LOG_TYPE_CONSUME:
      return {
        label: t('Consume'),
        variant: 'green' as StatusBadgeProps['variant'],
      }
    case LOG_TYPE_REFUND:
      return {
        label: t('Refund'),
        variant: 'blue' as StatusBadgeProps['variant'],
      }
    case LOG_TYPE_ERROR:
      return {
        label: t('Error'),
        variant: 'red' as StatusBadgeProps['variant'],
      }
    default:
      return {
        label: t('Unknown'),
        variant: 'neutral' as StatusBadgeProps['variant'],
      }
  }
}

function getLogRowTint(type: number) {
  switch (type) {
    case LOG_TYPE_ERROR:
      return 'bg-rose-50/40 dark:bg-rose-950/20'
    case LOG_TYPE_REFUND:
      return 'bg-blue-50/30 dark:bg-blue-950/15'
    default:
      return ''
  }
}

function MetricCard(props: {
  label: string
  value: string
  accent?: 'default' | 'success' | 'warning'
  mono?: boolean
}) {
  let accent = 'text-foreground'
  if (props.accent === 'success') {
    accent = 'text-emerald-600 dark:text-emerald-400'
  } else if (props.accent === 'warning') {
    accent = 'text-amber-600 dark:text-amber-400'
  }

  return (
    <div className='bg-muted/35 flex min-h-[76px] min-w-0 flex-col justify-center rounded-lg border px-3 py-2.5'>
      <div className='text-muted-foreground text-xs font-medium'>
        {props.label}
      </div>
      <div
        className={cn(
          'mt-1 truncate text-base font-semibold tabular-nums',
          props.mono && 'font-mono text-[15px]',
          accent
        )}
      >
        {props.value}
      </div>
    </div>
  )
}

function KeyInfoPanel({ data }: { data: KeyLookupData }) {
  const { t } = useTranslation()
  const token = data.token

  return (
    <Card className='overflow-hidden'>
      <CardContent className='p-4'>
        <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-5'>
          <div className='bg-muted/25 flex min-h-[76px] min-w-0 flex-col justify-center rounded-lg border px-3 py-2.5'>
            <div className='flex min-w-0 items-center gap-2'>
              <span className='truncate text-base font-semibold'>
                {token.name || t('Unnamed key')}
              </span>
              <Badge
                variant='outline'
                className={cn(
                  'h-6 shrink-0 rounded-md',
                  statusClassName(token.status)
                )}
              >
                {statusLabel(token.status, t)}
              </Badge>
            </div>
            {token.current_group_ratio != null && (
              <span className='text-muted-foreground mt-1 text-xs tabular-nums'>
                {t(
                  token.has_special_group_ratio
                    ? 'User Exclusive Ratio'
                    : 'Group Ratio'
                )}{' '}
                {Number(token.current_group_ratio.toFixed(4))}x
              </span>
            )}
          </div>
          <MetricCard
            label={t('Remaining quota')}
            value={
              token.unlimited_quota
                ? t('Unlimited')
                : formatLogQuota(token.remain_quota)
            }
            accent='success'
            mono={!token.unlimited_quota}
          />
          <MetricCard
            label={t('Used quota')}
            value={formatLogQuota(token.used_quota)}
            mono
          />
          <MetricCard
            label={t('Total quota')}
            value={
              token.unlimited_quota
                ? t('Unlimited')
                : formatLogQuota(token.total_quota)
            }
            mono={!token.unlimited_quota}
          />
          <MetricCard
            label={t('Expires at')}
            value={
              token.expired_time === -1
                ? t('Never')
                : formatTimestampToDate(token.expired_time)
            }
            accent={token.expired_time === -1 ? 'success' : 'default'}
            mono={token.expired_time !== -1}
          />
        </div>
      </CardContent>
    </Card>
  )
}

function TokensCell({ log }: { log: KeyLookupLog }) {
  const { t } = useTranslation()
  const cacheTotal = getCacheReadTokens(log) + getCacheWriteTokens(log)
  const hasPrimaryTokens = log.prompt_tokens > 0 || log.completion_tokens > 0

  if (!hasPrimaryTokens && cacheTotal === 0) {
    return <span className='text-muted-foreground/40 text-xs'>-</span>
  }

  return (
    <div className='flex min-w-0 flex-col gap-0.5'>
      {hasPrimaryTokens && (
        <span className='font-mono text-xs font-medium tabular-nums'>
          {formatTokens(log.prompt_tokens)} /{' '}
          {formatTokens(log.completion_tokens)}
        </span>
      )}
      {cacheTotal > 0 && (
        <span className='text-muted-foreground/60 truncate text-xs'>
          {t('Cache')} {formatTokens(cacheTotal)}
        </span>
      )}
    </div>
  )
}

function QuotaPill({ value }: { value: number }) {
  return (
    <span className='border-border/80 bg-muted/60 inline-flex h-6 w-fit items-center rounded-md border px-2 [font-family:var(--font-body)] text-sm leading-none font-semibold tabular-nums'>
      {formatLogQuota(value)}
    </span>
  )
}

function LogsTable({ logs }: { logs: KeyLookupLog[] }) {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const totalPages = Math.max(1, Math.ceil(logs.length / PAGE_SIZE))
  const currentPage = Math.min(page, totalPages)
  const keyedLogs = useMemo(
    () =>
      logs.map((log, position) => ({
        log,
        rowKey: `${log.created_at}-${log.type}-${position}`,
      })),
    [logs]
  )
  const visibleLogs = useMemo(
    () =>
      keyedLogs.slice((currentPage - 1) * PAGE_SIZE, currentPage * PAGE_SIZE),
    [currentPage, keyedLogs]
  )
  const keyedPageNumbers = useMemo(
    () =>
      getPageNumbers(currentPage, totalPages).map((pageNumber, position) => ({
        pageNumber,
        pageKey: `${pageNumber}-${position}`,
      })),
    [currentPage, totalPages]
  )

  useEffect(() => {
    setPage(1)
  }, [logs])

  if (logs.length === 0) {
    return (
      <Empty className='min-h-[260px] border'>
        <EmptyHeader>
          <EmptyMedia variant='icon'>
            <KeyRound className='size-4' />
          </EmptyMedia>
          <EmptyTitle>{t('No usage records')}</EmptyTitle>
          <EmptyDescription>
            {t('No recent usage was found for this key.')}
          </EmptyDescription>
        </EmptyHeader>
      </Empty>
    )
  }

  return (
    <Card className='overflow-hidden'>
      <CardHeader className='px-5 py-4'>
        <CardTitle className='text-lg'>{t('Usage records')}</CardTitle>
        <CardDescription className='text-sm'>
          {t('Showing the latest {{count}} records.', { count: logs.length })}
        </CardDescription>
      </CardHeader>
      <CardContent className='space-y-3 px-5 pb-5'>
        <div className='rounded-lg border'>
          <Table className='w-full min-w-[1170px] table-fixed text-sm'>
            <colgroup>
              <col className='w-[165px]' />
              <col className='w-[160px]' />
              <col className='w-[85px]' />
              <col className='w-[135px]' />
              <col className='w-[100px]' />
              <col className='w-[135px]' />
              <col className='w-[220px]' />
              <col className='w-[170px]' />
            </colgroup>
            <TableHeader className='bg-muted/45'>
              <TableRow className='hover:bg-transparent'>
                <TableHead className='text-muted-foreground h-10 px-3 text-xs font-medium'>
                  {t('Time')}
                </TableHead>
                <TableHead className='text-muted-foreground h-10 px-3 text-xs font-medium'>
                  {t('Model')}
                </TableHead>
                <TableHead className='text-muted-foreground h-10 px-3 text-left text-xs font-medium'>
                  {t('Stream')}
                </TableHead>
                <TableHead className='text-muted-foreground h-10 px-3 text-left text-xs font-medium'>
                  {t('Tokens')}
                </TableHead>
                <TableHead className='text-muted-foreground h-10 px-3 text-left text-xs font-medium'>
                  {t('Cost')}
                </TableHead>
                <TableHead className='text-muted-foreground h-10 px-3 text-left text-xs font-medium'>
                  {t('Timing')}
                </TableHead>
                <TableHead className='text-muted-foreground h-10 px-3 text-left text-xs font-medium'>
                  {t('Pricing')}
                </TableHead>
                <TableHead className='text-muted-foreground h-10 px-3 text-xs font-medium'>
                  {t('Endpoint')}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {visibleLogs.map(({ log, rowKey }) => {
                const typeMeta = getLogTypeMeta(log.type, t)
                return (
                  <TableRow
                    key={rowKey}
                    className={cn('hover:bg-muted/30', getLogRowTint(log.type))}
                  >
                    <TableCell className='text-muted-foreground h-14 px-3 whitespace-nowrap'>
                      <div className='flex flex-col gap-0.5'>
                        <span className='font-mono text-xs tabular-nums'>
                          {formatTimestampToDate(log.created_at)}
                        </span>
                        <StatusBadge
                          label={typeMeta.label}
                          variant={typeMeta.variant}
                          size='sm'
                          type='text'
                          copyable={false}
                          className='!text-xs [&_span]:!text-xs'
                        />
                      </div>
                    </TableCell>
                    <TableCell className='h-14 px-3'>
                      <div className='flex max-w-[198px] min-w-0'>
                        {log.model_name ? (
                          <ModelBadge modelName={log.model_name} />
                        ) : (
                          <span className='text-muted-foreground/60 text-xs'>
                            -
                          </span>
                        )}
                      </div>
                    </TableCell>
                    <TableCell className='h-14 px-3 text-left'>
                      {isTimingLogType(log.type) ? (
                        <StreamTpsCell
                          isStream={log.is_stream}
                          tokensPerSecond={
                            log.use_time > 0 && log.completion_tokens > 0
                              ? log.completion_tokens / log.use_time
                              : null
                          }
                        />
                      ) : (
                        <span className='text-muted-foreground/40 text-xs'>
                          —
                        </span>
                      )}
                    </TableCell>
                    <TableCell className='h-14 px-3 text-left'>
                      <TokensCell log={log} />
                    </TableCell>
                    <TableCell className='h-14 px-3 text-left'>
                      <QuotaPill value={log.quota} />
                    </TableCell>
                    <TableCell className='h-14 px-3 text-left'>
                      {isTimingLogType(log.type) ? (
                        <TimingMetricsCell
                          useTimeSec={log.use_time}
                          completionTokens={log.completion_tokens}
                          frtMs={log.first_response_time_ms}
                          isStream={log.is_stream}
                        />
                      ) : (
                        <span className='text-muted-foreground/40 text-xs'>
                          —
                        </span>
                      )}
                    </TableCell>
                    <TableCell className='h-14 px-3 text-left'>
                      <PricingCell log={log} />
                    </TableCell>
                    <TableCell className='h-14 px-3'>
                      <div className='flex min-w-0 flex-col gap-0.5'>
                        <span
                          className='text-muted-foreground truncate text-sm'
                          title={log.request_path || undefined}
                        >
                          {log.request_path || '-'}
                        </span>
                        {log.type === LOG_TYPE_ERROR && log.detail && (
                          <span
                            className='truncate text-xs text-red-500/80'
                            title={log.detail}
                          >
                            {log.detail}
                          </span>
                        )}
                      </div>
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        </div>
        <div className='flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between'>
          <div className='text-muted-foreground text-sm'>
            {t('Page {{current}} of {{total}}', {
              current: currentPage,
              total: totalPages,
            })}
          </div>
          <div className='flex items-center gap-1.5'>
            <Button
              variant='outline'
              className='size-8 p-0'
              disabled={currentPage <= 1}
              onClick={() => setPage((v) => Math.max(1, v - 1))}
            >
              <span className='sr-only'>{t('Go to previous page')}</span>
              <ChevronLeft className='size-4' />
            </Button>
            {keyedPageNumbers.map(({ pageNumber, pageKey }) =>
              pageNumber === '...' ? (
                <span
                  key={pageKey}
                  className='text-muted-foreground px-1 text-sm'
                >
                  ...
                </span>
              ) : (
                <Button
                  key={pageNumber}
                  variant={currentPage === pageNumber ? 'default' : 'outline'}
                  className='h-8 min-w-8 px-2'
                  onClick={() => setPage(pageNumber as number)}
                >
                  <span className='sr-only'>Go to page {pageNumber}</span>
                  {pageNumber}
                </Button>
              )
            )}
            <Button
              variant='outline'
              className='size-8 p-0'
              disabled={currentPage >= totalPages}
              onClick={() => setPage((v) => Math.min(totalPages, v + 1))}
            >
              <span className='sr-only'>{t('Go to next page')}</span>
              <ChevronRight className='size-4' />
            </Button>
          </div>
        </div>
      </CardContent>
    </Card>
  )
}

export function KeyLookup() {
  const { t } = useTranslation()
  const { status, loading: statusLoading } = useStatus()
  const [key, setKey] = useState('')
  const [data, setData] = useState<KeyLookupData | null>(null)
  const [loading, setLoading] = useState(false)
  const [inputHidden, setInputHidden] = useState(true)
  const [turnstileOpen, setTurnstileOpen] = useState(false)
  const [turnstileWidgetKey, setTurnstileWidgetKey] = useState(0)
  const submittingRef = useRef(false)

  const turnstileEnabled = Boolean(
    status?.turnstile_key_lookup_check ?? status?.turnstile_check
  )
  const turnstileSiteKey = String(status?.turnstile_site_key || '')

  const submitLookup = useCallback(
    async (turnstile?: string) => {
      if (submittingRef.current) {
        return
      }
      const trimmed = key.trim()
      if (!trimmed) {
        toast.error(t('Please enter a key.'))
        return
      }

      submittingRef.current = true
      setLoading(true)
      try {
        const res = await queryKeyUsage({ key: trimmed, turnstile })
        if (!res.success || !res.data) {
          toast.error(res.message || t('Query failed'))
          if (turnstile) {
            setTurnstileWidgetKey((v) => v + 1)
          }
          return
        }
        setData(res.data)
        setInputHidden(true)
        setTurnstileOpen(false)
        toast.success(t('Query completed'))
      } catch {
        toast.error(t('Query failed'))
        if (turnstile) {
          setTurnstileWidgetKey((v) => v + 1)
        }
      } finally {
        submittingRef.current = false
        setLoading(false)
      }
    },
    [key, t]
  )

  const handleQuery = useCallback(() => {
    if (!key.trim()) {
      toast.error(t('Please enter a key.'))
      return
    }
    if (statusLoading || !status) {
      return
    }
    if (turnstileEnabled && !turnstileSiteKey) {
      toast.error(t('Turnstile is enabled but site key is empty.'))
      return
    }
    if (!turnstileEnabled) {
      toast.error(t('Turnstile is not enabled.'))
      return
    }
    setTurnstileOpen(true)
  }, [key, status, statusLoading, t, turnstileEnabled, turnstileSiteKey])

  let queryIcon = <Search className='size-4' />
  if (loading || statusLoading) {
    queryIcon = <Spinner className='size-4' />
  }

  return (
    <PublicLayout showMainContainer={false}>
      <Dialog
        open={turnstileOpen}
        onOpenChange={(open) => {
          setTurnstileOpen(open)
          if (!open) {
            setTurnstileWidgetKey((v) => v + 1)
          }
        }}
      >
        <DialogContent className='sm:max-w-md'>
          <DialogHeader>
            <DialogTitle>{t('Security Check')}</DialogTitle>
          </DialogHeader>
          <div className='text-muted-foreground text-sm'>
            {t('Please complete the security check to continue.')}
          </div>
          <div className='flex justify-center py-4'>
            <Turnstile
              key={turnstileWidgetKey}
              siteKey={turnstileSiteKey}
              onVerify={(token) => submitLookup(token)}
              onExpire={() => setTurnstileWidgetKey((v) => v + 1)}
            />
          </div>
        </DialogContent>
      </Dialog>

      <PageTransition className='mx-auto w-full max-w-[1500px] px-3 pt-20 pb-8 sm:px-6 sm:pt-24 lg:px-8'>
        <div className='mb-5 flex flex-col gap-2 sm:mb-6'>
          <div className='flex items-center gap-2'>
            <div className='bg-primary/10 text-primary flex size-9 items-center justify-center rounded-lg'>
              <KeyRound className='size-4' />
            </div>
            <div>
              <h1 className='text-2xl font-semibold tracking-tight'>
                {t('Key Usage Lookup')}
              </h1>
              <p className='text-muted-foreground text-sm'>
                {t('Query key balance and recent usage.')}
              </p>
            </div>
          </div>
        </div>

        <Card className='mb-4'>
          <CardContent className='pt-0'>
            <div className='flex flex-col gap-3 lg:flex-row lg:items-center'>
              <InputGroup className='h-11 flex-1'>
                <InputGroupAddon>
                  <Search className='size-4' />
                </InputGroupAddon>
                <InputGroupInput
                  type={inputHidden ? 'password' : 'text'}
                  disabled={loading}
                  value={key}
                  autoComplete='off'
                  spellCheck={false}
                  placeholder={t('Enter key')}
                  onChange={(event) => setKey(event.target.value)}
                  onKeyDown={(event) => {
                    if (event.key === 'Enter') {
                      handleQuery()
                    }
                  }}
                />
                <InputGroupAddon align='inline-end'>
                  <InputGroupButton
                    size='icon-xs'
                    onClick={() => setInputHidden((v) => !v)}
                  >
                    {inputHidden ? (
                      <Eye className='size-3.5' />
                    ) : (
                      <EyeOff className='size-3.5' />
                    )}
                    <span className='sr-only'>
                      {inputHidden ? t('Show') : t('Hide')}
                    </span>
                  </InputGroupButton>
                </InputGroupAddon>
              </InputGroup>
              <Button
                className='lg:shrink-0'
                onClick={handleQuery}
                disabled={loading || statusLoading || !status}
              >
                {queryIcon}
                {t('Query')}
              </Button>
            </div>
          </CardContent>
        </Card>

        {data ? (
          <div className='space-y-4'>
            <KeyInfoPanel data={data} />
            <LogsTable logs={data.logs} />
          </div>
        ) : (
          <Empty className='min-h-[360px] border'>
            <EmptyHeader>
              <EmptyMedia variant='icon'>
                <CheckCircle2 className='size-4' />
              </EmptyMedia>
              <EmptyTitle>{t('Ready to query')}</EmptyTitle>
              <EmptyDescription>
                {t('Enter a key to view its balance and latest usage records.')}
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        )}
      </PageTransition>
    </PublicLayout>
  )
}
