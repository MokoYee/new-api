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
import type { PointerEvent as ReactPointerEvent, ReactNode } from 'react'
import { Headphones, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { IconTelegram, IconWhatsapp } from '@/assets/brand-icons'
import {
  DEFAULT_CUSTOMER_SERVICE_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { cn } from '@/lib/utils'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'

type CustomerServiceChannel = {
  id: 'telegram' | 'whatsapp'
  name: string
  label?: string
  qrCodeUrl: string
  contactUrl?: string
  icon: ReactNode
  accentClassName: string
}

function isSafeHttpsUrl(value: string) {
  try {
    const url = new URL(value)
    return url.protocol === 'https:' && Boolean(url.host)
  } catch {
    return false
  }
}

function useCustomerServiceChannels() {
  const config = useSystemConfigStore(
    (state) => state.config.customerService ?? DEFAULT_CUSTOMER_SERVICE_CONFIG
  )

  return useMemo(() => {
    if (!config.enabled) {
      return { workTime: config.workTime, channels: [] }
    }

    const channels: CustomerServiceChannel[] = []
    const telegramLabel = config.telegram.label.trim()
    const telegramContactUrl = config.telegram.contactUrl.trim()
    if (isSafeHttpsUrl(config.telegram.qrCodeUrl)) {
      channels.push({
        id: 'telegram',
        name: 'Telegram',
        label: telegramLabel,
        qrCodeUrl: config.telegram.qrCodeUrl,
        contactUrl: isSafeHttpsUrl(telegramContactUrl)
          ? telegramContactUrl
          : undefined,
        icon: <IconTelegram className='size-5' />,
        accentClassName: 'text-sky-500',
      })
    }

    const whatsappLabel = config.whatsapp.label.trim()
    const whatsappContactUrl = config.whatsapp.contactUrl.trim()
    if (isSafeHttpsUrl(config.whatsapp.qrCodeUrl)) {
      channels.push({
        id: 'whatsapp',
        name: 'WhatsApp',
        label: whatsappLabel,
        qrCodeUrl: config.whatsapp.qrCodeUrl,
        contactUrl: isSafeHttpsUrl(whatsappContactUrl)
          ? whatsappContactUrl
          : undefined,
        icon: <IconWhatsapp className='size-5' />,
        accentClassName: 'text-emerald-500',
      })
    }

    return { workTime: config.workTime, channels }
  }, [config])
}

export function CustomerServiceWidget() {
  const { t, i18n } = useTranslation()
  const { copiedText, copyToClipboard } = useCopyToClipboard({
    notify: false,
    resetAfterMs: 1000,
  })
  const widgetRef = useRef<HTMLDivElement>(null)
  const dragStateRef = useRef<{
    dragging: boolean
    moved: boolean
    startY: number
  } | null>(null)
  const ignoreNextClickRef = useRef(false)
  const [open, setOpen] = useState(false)
  const [widgetTop, setWidgetTop] = useState<number | null>(null)
  const [loadedQrCodes, setLoadedQrCodes] = useState<Set<string>>(
    () => new Set()
  )
  const [selectedId, setSelectedId] = useState<
    CustomerServiceChannel['id'] | null
  >(null)
  const { workTime, channels } = useCustomerServiceChannels()

  const selected =
    (selectedId
      ? channels.find((channel) => channel.id === selectedId)
      : undefined) ?? channels[0]
  const selectedQrLoaded = selected
    ? loadedQrCodes.has(selected.qrCodeUrl)
    : false
  const isChineseLocale = (
    i18n.resolvedLanguage ||
    i18n.language ||
    ''
  ).startsWith('zh')

  const closeWidget = useCallback(() => {
    setOpen(false)
    setSelectedId(null)
  }, [])

  const handleToggle = () => {
    setOpen((current) => {
      const next = !current
      if (!next) {
        setSelectedId(null)
      } else {
        setSelectedId(channels[0]?.id ?? null)
      }
      return next
    })
  }

  useEffect(() => {
    if (!open) return

    if (channels.length === 0) {
      closeWidget()
      return
    }

    const handlePointerDown = (event: PointerEvent) => {
      if (
        event.target instanceof Node &&
        !widgetRef.current?.contains(event.target)
      ) {
        closeWidget()
      }
    }

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        closeWidget()
      }
    }

    document.addEventListener('pointerdown', handlePointerDown)
    document.addEventListener('keydown', handleKeyDown)

    return () => {
      document.removeEventListener('pointerdown', handlePointerDown)
      document.removeEventListener('keydown', handleKeyDown)
    }
  }, [channels.length, closeWidget, open])

  useEffect(() => {
    let cancelled = false
    const urls = Array.from(new Set(channels.map((channel) => channel.qrCodeUrl)))

    setLoadedQrCodes((current) => {
      const next = new Set<string>()
      for (const url of current) {
        if (urls.includes(url)) {
          next.add(url)
        }
      }
      return next
    })

    urls.forEach((url) => {
      const image = new Image()
      image.onload = () => {
        if (cancelled) return
        setLoadedQrCodes((current) => {
          if (current.has(url)) return current
          const next = new Set(current)
          next.add(url)
          return next
        })
      }
      image.src = url
    })

    return () => {
      cancelled = true
    }
  }, [channels])

  const handleBlur = () => {
    window.setTimeout(() => {
      const activeElement = document.activeElement
      if (
        open &&
        activeElement instanceof Node &&
        !widgetRef.current?.contains(activeElement)
      ) {
        closeWidget()
      }
    }, 0)
  }

  const handleWidgetPointerDown = (event: ReactPointerEvent) => {
    dragStateRef.current = {
      dragging: true,
      moved: false,
      startY: event.clientY,
    }
    event.currentTarget.setPointerCapture(event.pointerId)
  }

  const handleWidgetPointerMove = (event: ReactPointerEvent) => {
    const dragState = dragStateRef.current
    if (!dragState?.dragging) return

    if (Math.abs(event.clientY - dragState.startY) > 4) {
      dragState.moved = true
    }
    if (!dragState.moved) return

    const minY = 96
    const maxY = Math.max(minY, window.innerHeight - 96)
    setWidgetTop(Math.min(maxY, Math.max(minY, event.clientY)))
  }

  const handleWidgetPointerUp = (event: ReactPointerEvent) => {
    const dragState = dragStateRef.current
    if (dragState?.moved) {
      ignoreNextClickRef.current = true
    }
    dragStateRef.current = null
    if (event.currentTarget.hasPointerCapture(event.pointerId)) {
      event.currentTarget.releasePointerCapture(event.pointerId)
    }
  }

  const handleWidgetButtonClick = () => {
    if (ignoreNextClickRef.current) {
      ignoreNextClickRef.current = false
      return
    }
    handleToggle()
  }

  if (channels.length === 0) return null

  return (
    <div
      ref={widgetRef}
      onBlur={handleBlur}
      style={{ top: widgetTop ?? '50%' }}
      className='fixed right-4 z-40 flex -translate-y-1/2 items-center gap-3 px-0 sm:gap-5'
    >
      {open ? (
        <div className='flex max-w-[calc(100vw-4.75rem)] flex-col-reverse items-end gap-3 sm:max-w-[min(86vw,760px)] sm:flex-row sm:items-center sm:gap-5'>
          {selected ? (
            <div className='bg-background/95 flex w-[min(76vw,310px)] shrink-0 flex-col items-center gap-4 rounded-2xl border border-border/70 px-5 py-5 shadow-xl backdrop-blur supports-backdrop-filter:bg-background/80 sm:w-[340px] sm:px-7 sm:py-6'>
              <div className='bg-background relative flex aspect-square w-[210px] items-center justify-center overflow-hidden rounded-2xl border border-border p-2 shadow-sm sm:w-[260px]'>
                {!selectedQrLoaded ? (
                  <div className='bg-muted absolute inset-2 animate-pulse rounded-xl' />
                ) : null}
                <img
                  key={`${selected.id}-${selected.qrCodeUrl}`}
                  src={selected.qrCodeUrl}
                  alt={`${selected.name} ${t('QR code')}`}
                  className={cn(
                    'relative max-h-full max-w-full object-contain transition-opacity duration-150',
                    selectedQrLoaded ? 'opacity-100' : 'opacity-0'
                  )}
                  loading='eager'
                  onLoad={() => {
                    setLoadedQrCodes((current) => {
                      if (current.has(selected.qrCodeUrl)) return current
                      const next = new Set(current)
                      next.add(selected.qrCodeUrl)
                      return next
                    })
                  }}
                />
              </div>
              <div className='flex w-full min-w-0 flex-col items-center gap-1.5 text-center'>
                {selected.label ? (
                  <div className='relative flex max-w-full flex-col items-center'>
                    <Tooltip>
                      <TooltipTrigger
                        render={
                          <button
                            type='button'
                            className='text-foreground inline-block max-w-full truncate text-lg font-semibold outline-none hover:text-primary focus-visible:text-primary'
                            onClick={() =>
                              copyToClipboard(selected.label ?? '')
                            }
                          />
                        }
                      >
                        {selected.label}
                      </TooltipTrigger>
                      <TooltipContent>
                        <p>{t('Click to copy')}</p>
                      </TooltipContent>
                    </Tooltip>
                    {copiedText === selected.label ? (
                      <div className='absolute top-full mt-2 rounded-md bg-popover px-3 py-1.5 text-sm font-medium text-popover-foreground shadow-md ring-1 ring-border'>
                        <span className='absolute left-1/2 top-0 size-2 -translate-x-1/2 -translate-y-1/2 rotate-45 border-l border-t border-border bg-popover' />
                        {t('Copied')}
                      </div>
                    ) : null}
                  </div>
                ) : null}
                {selected.contactUrl ? (
                  <a
                    href={selected.contactUrl}
                    target='_blank'
                    rel='noopener noreferrer'
                    className='inline-flex h-8 items-center rounded-md px-2 text-sm font-semibold text-blue-600 underline-offset-4 hover:text-blue-700 hover:underline dark:text-blue-400 dark:hover:text-blue-300'
                  >
                    {t('Contact')}
                  </a>
                ) : null}
              </div>
            </div>
          ) : null}

          <div className='bg-background/95 relative flex w-[min(76vw,260px)] shrink-0 flex-col rounded-2xl border border-border/70 p-3.5 shadow-xl backdrop-blur supports-backdrop-filter:bg-background/80 sm:w-[270px] sm:p-4'>
            <button
              type='button'
              onClick={closeWidget}
              className='absolute right-3 top-3 inline-flex size-8 items-center justify-center rounded-full text-muted-foreground outline-none hover:bg-muted hover:text-foreground focus-visible:ring-3 focus-visible:ring-primary/30'
              aria-label={t('Close')}
            >
              <X className='size-5' aria-hidden='true' />
            </button>
            <div className='flex flex-col items-start gap-2 pr-7'>
              {channels.map((channel) => {
                const active = channel.id === selected?.id
                return (
                  <button
                    key={channel.id}
                    type='button'
                    onMouseEnter={() => setSelectedId(channel.id)}
                    onFocus={() => setSelectedId(channel.id)}
                    onClick={() => setSelectedId(channel.id)}
                    className={cn(
                      'flex min-w-[190px] items-center gap-3 rounded-xl px-3 py-3 text-left transition',
                      active
                        ? 'bg-muted text-primary shadow-sm'
                        : 'text-foreground hover:bg-muted/60'
                    )}
                  >
                    <span
                      className={cn(
                        'flex size-9 shrink-0 items-center justify-center rounded-full bg-background',
                        channel.accentClassName
                      )}
                    >
                      {channel.icon}
                    </span>
                    <span className='flex min-w-0 flex-1 flex-col gap-0.5'>
                      <span className='truncate text-base font-semibold'>
                        {channel.name}
                      </span>
                      {workTime ? (
                        <span className='text-muted-foreground truncate text-xs'>
                          {workTime}
                        </span>
                      ) : null}
                    </span>
                  </button>
                )
              })}
            </div>
          </div>
        </div>
      ) : null}

      <button
        type='button'
        onClick={handleWidgetButtonClick}
        onPointerDown={handleWidgetPointerDown}
        onPointerMove={handleWidgetPointerMove}
        onPointerUp={handleWidgetPointerUp}
        onPointerCancel={handleWidgetPointerUp}
        className='flex w-[4.25rem] cursor-grab touch-none flex-col items-center gap-2 rounded-3xl border border-border/70 bg-card/95 px-3 py-5 text-card-foreground shadow-xl outline-none backdrop-blur transition-[transform,background-color,border-color,box-shadow] hover:-translate-x-0.5 hover:border-primary/40 hover:bg-accent active:cursor-grabbing focus-visible:ring-3 focus-visible:ring-primary/30 supports-backdrop-filter:bg-card/85'
        aria-label={t('Contact Service')}
        aria-expanded={open}
      >
        <Headphones
          className='size-7 text-primary'
          strokeWidth={2}
          aria-hidden='true'
        />
        {isChineseLocale ? (
          <span className='flex flex-col items-center text-xl font-semibold leading-none'>
            {'联系客服'.split('').map((char) => (
              <span key={char}>{char}</span>
            ))}
          </span>
        ) : (
          <span className='text-center text-sm font-semibold leading-tight'>
            {t('Contact Service')}
          </span>
        )}
      </button>
    </div>
  )
}
