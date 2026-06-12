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
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  ChevronLeft,
  ChevronRight,
  CheckCircle2,
  Copy,
  Eye,
  EyeOff,
  KeyRound,
  Search,
  ShieldCheck,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { PublicLayout } from '@/components/layout'
import { PageTransition } from '@/components/page-transition'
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
import { Turnstile } from '@/components/turnstile'
import { copyToClipboard } from '@/lib/copy-to-clipboard'
import {
  formatLogQuota,
  formatTimestampToDate,
  formatTokens,
  formatUseTime,
} from '@/lib/format'
import { cn, getPageNumbers } from '@/lib/utils'
import { useStatus } from '@/hooks/use-status'
import { queryKeyUsage } from './api'
import type { KeyLookupData, KeyLookupLog } from './types'

const PAGE_SIZE = 10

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

function visibleKey(maskedKey: string, hidden: boolean) {
  if (hidden) return 'sk-••••••••••••••••'
  return maskedKey.startsWith('sk-') ? maskedKey : `sk-${maskedKey}`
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

function MetricCard(props: {
  label: string
  value: string
  accent?: 'default' | 'success' | 'warning'
}) {
  const accent =
    props.accent === 'success'
      ? 'text-emerald-600 dark:text-emerald-400'
      : props.accent === 'warning'
        ? 'text-amber-600 dark:text-amber-400'
        : 'text-foreground'

  return (
    <div className='bg-muted/35 rounded-lg border px-3 py-2.5'>
      <div className='text-muted-foreground text-xs font-medium'>
        {props.label}
      </div>
      <div className={cn('mt-1 truncate text-base font-semibold', accent)}>
        {props.value}
      </div>
    </div>
  )
}

function KeyInfoPanel({
  data,
  hidden,
  onToggleHidden,
  onCopy,
}: {
  data: KeyLookupData
  hidden: boolean
  onToggleHidden: () => void
  onCopy: () => void
}) {
  const { t } = useTranslation()
  const token = data.token

  return (
    <Card>
      <CardHeader className='gap-2 sm:flex-row sm:items-start sm:justify-between'>
        <div className='min-w-0'>
          <CardTitle className='flex flex-wrap items-center gap-2'>
            <span className='truncate'>{token.name || t('Unnamed key')}</span>
            <Badge
              variant='outline'
              className={cn('h-6 rounded-md', statusClassName(token.status))}
            >
              {statusLabel(token.status, t)}
            </Badge>
            {token.unlimited_quota && (
              <Badge variant='outline' className='h-6 rounded-md'>
                {t('Unlimited')}
              </Badge>
            )}
          </CardTitle>
          <CardDescription className='mt-1 flex min-w-0 items-center gap-2'>
            <code className='bg-muted text-foreground inline-flex max-w-full rounded px-1.5 py-0.5 text-xs'>
              {visibleKey(token.key, hidden)}
            </code>
          </CardDescription>
        </div>
        <div className='flex shrink-0 items-center gap-2'>
          <Button variant='outline' size='sm' onClick={onToggleHidden}>
            {hidden ? <Eye className='size-4' /> : <EyeOff className='size-4' />}
            {hidden ? t('Show') : t('Hide')}
          </Button>
          <Button variant='outline' size='sm' onClick={onCopy}>
            <Copy className='size-4' />
            {t('Copy')}
          </Button>
        </div>
      </CardHeader>
      <CardContent>
        <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-4'>
          <MetricCard
            label={t('Remaining quota')}
            value={
              token.unlimited_quota
                ? t('Unlimited')
                : formatLogQuota(token.remain_quota)
            }
            accent='success'
          />
          <MetricCard
            label={t('Used quota')}
            value={formatLogQuota(token.used_quota)}
          />
          <MetricCard
            label={t('Total quota')}
            value={
              token.unlimited_quota
                ? t('Unlimited')
                : formatLogQuota(token.total_quota)
            }
          />
          <MetricCard
            label={t('Expires at')}
            value={
              token.expired_time === -1
                ? t('Never')
                : formatTimestampToDate(token.expired_time)
            }
            accent={token.expired_time === -1 ? 'success' : 'default'}
          />
        </div>
      </CardContent>
    </Card>
  )
}

function LogsTable({ logs }: { logs: KeyLookupLog[] }) {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const totalPages = Math.max(1, Math.ceil(logs.length / PAGE_SIZE))
  const currentPage = Math.min(page, totalPages)
  const pageNumbers = getPageNumbers(currentPage, totalPages)
  const visibleLogs = useMemo(
    () => logs.slice((currentPage - 1) * PAGE_SIZE, currentPage * PAGE_SIZE),
    [currentPage, logs]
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
    <Card>
      <CardHeader>
        <CardTitle>{t('Usage records')}</CardTitle>
        <CardDescription>
          {t('Showing the latest {{count}} records.', { count: logs.length })}
        </CardDescription>
      </CardHeader>
      <CardContent className='space-y-3'>
        <div className='overflow-hidden rounded-lg border'>
          <Table className='table-fixed text-[13px] [&_td]:text-[13px] [&_td_*]:text-[13px] [&_th]:text-[13px] [&_th_*]:text-[13px]'>
            <TableHeader className='bg-muted/30'>
              <TableRow>
                <TableHead className='w-[156px]'>{t('Time')}</TableHead>
                <TableHead className='w-[150px]'>{t('Model')}</TableHead>
                <TableHead className='w-[86px] text-right'>
                  {t('Prompt')}
                </TableHead>
                <TableHead className='w-[86px] text-right'>
                  {t('Completion')}
                </TableHead>
                <TableHead className='w-[86px] text-right'>
                  {t('Cache')}
                </TableHead>
                <TableHead className='w-[112px] text-right'>
                  {t('Usage')}
                </TableHead>
                <TableHead className='w-[78px] text-right'>
                  {t('Duration')}
                </TableHead>
                <TableHead className='w-[170px]'>{t('Detail')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {visibleLogs.map((log, index) => (
                <TableRow key={`${log.created_at}-${index}`}>
                  <TableCell className='text-muted-foreground py-2 whitespace-nowrap'>
                    {formatTimestampToDate(log.created_at)}
                  </TableCell>
                  <TableCell className='py-2'>
                    <div className='flex max-w-[150px] min-w-0 items-center gap-2'>
                      <span className='truncate font-semibold'>
                        {log.model_name || '-'}
                      </span>
                      {log.type === 6 && (
                        <Badge variant='outline' className='h-5 rounded-md'>
                          {t('Refund')}
                        </Badge>
                      )}
                    </div>
                  </TableCell>
                  <TableCell className='py-2 text-right'>
                    {formatTokens(log.prompt_tokens)}
                  </TableCell>
                  <TableCell className='py-2 text-right'>
                    {formatTokens(log.completion_tokens)}
                  </TableCell>
                  <TableCell className='py-2 text-right'>
                    {formatTokens(
                      getCacheReadTokens(log) + getCacheWriteTokens(log)
                    )}
                  </TableCell>
                  <TableCell className='py-2 text-right font-semibold'>
                    {formatLogQuota(log.quota)}
                  </TableCell>
                  <TableCell className='py-2 text-right'>
                    {formatUseTime(log.use_time || 0)}
                  </TableCell>
                  <TableCell className='py-2'>
                    <div className='truncate text-muted-foreground'>
                      {log.detail || log.request_path || '-'}
                    </div>
                  </TableCell>
                </TableRow>
              ))}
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
            {pageNumbers.map((pageNumber, index) =>
              pageNumber === '...' ? (
                <span
                  key={`${pageNumber}-${index}`}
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
  const [resultKeyHidden, setResultKeyHidden] = useState(true)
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
        setResultKeyHidden(true)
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
  }, [
    key,
    status,
    statusLoading,
    t,
    turnstileEnabled,
    turnstileSiteKey,
  ])

  const handleCopyInfo = useCallback(async () => {
    if (!data) return
    const token = data.token
    const text = [
      `${t('Key Name')}: ${token.name || '-'}`,
      `${t('Key')}: ${visibleKey(token.key, false)}`,
      `${t('Status')}: ${statusLabel(token.status, t)}`,
      `${t('Remaining quota')}: ${
        token.unlimited_quota
          ? t('Unlimited')
          : formatLogQuota(token.remain_quota)
      }`,
      `${t('Used quota')}: ${formatLogQuota(token.used_quota)}`,
      `${t('Expires at')}: ${
        token.expired_time === -1
          ? t('Never')
          : formatTimestampToDate(token.expired_time)
      }`,
    ].join('\n')
    const ok = await copyToClipboard(text)
    toast[ok ? 'success' : 'error'](ok ? t('Copied') : t('Copy failed'))
  }, [data, t])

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

      <PageTransition className='mx-auto w-full max-w-7xl px-3 pt-20 pb-8 sm:px-6 sm:pt-24 lg:px-8'>
        <div className='mb-5 flex flex-col gap-2 sm:mb-6'>
          <div className='flex items-center gap-2'>
            <div className='bg-primary/10 text-primary flex size-9 items-center justify-center rounded-lg'>
              <KeyRound className='size-4' />
            </div>
            <div>
              <h1 className='text-2xl font-semibold tracking-tight'>
                {t('Key Lookup')}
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
                {loading || statusLoading ? (
                  <Spinner className='size-4' />
                ) : turnstileEnabled ? (
                  <ShieldCheck className='size-4' />
                ) : (
                  <Search className='size-4' />
                )}
                {t('Query')}
              </Button>
            </div>
          </CardContent>
        </Card>

        {data ? (
          <div className='space-y-4'>
            <KeyInfoPanel
              data={data}
              hidden={resultKeyHidden}
              onToggleHidden={() => setResultKeyHidden((v) => !v)}
              onCopy={handleCopyInfo}
            />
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
