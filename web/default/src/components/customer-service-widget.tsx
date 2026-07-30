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
import { Headphones, X } from 'lucide-react'
import {
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { useTranslation } from 'react-i18next'

import { IconTelegram, IconWhatsapp } from '@/assets/brand-icons'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { useMediaQuery } from '@/hooks/use-media-query'
import { cn } from '@/lib/utils'
import {
  DEFAULT_CUSTOMER_SERVICE_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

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
  const isMobile = useMediaQuery('(max-width: 639px)')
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
    const urls = [...new Set(channels.map((channel) => channel.qrCodeUrl))]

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
    if (isMobile) return

    dragStateRef.current = {
      dragging: true,
      moved: false,
      startY: event.clientY,
    }
    event.currentTarget.setPointerCapture(event.pointerId)
  }

  const handleWidgetPointerMove = (event: ReactPointerEvent) => {
    if (isMobile) return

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
    if (isMobile) return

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
      style={
        isMobile
          ? { bottom: 'calc(0.75rem + env(safe-area-inset-bottom, 0px))' }
          : { top: widgetTop ?? '50%' }
      }
      className='fixed right-3 z-40 flex items-end gap-2 px-0 sm:right-4 sm:-translate-y-1/2 sm:items-center sm:gap-5'
    >
      {open ? (
        <div className='absolute right-0 bottom-[calc(100%+0.75rem)] flex max-h-[calc(100dvh-7rem)] w-[min(22rem,calc(100vw-1.5rem))] flex-col gap-2 overflow-y-auto overscroll-contain sm:static sm:max-h-none sm:w-auto sm:max-w-[min(86vw,760px)] sm:flex-row sm:items-center sm:gap-5 sm:overflow-visible'>
          {selected ? (
            <div className='bg-background/95 border-border/70 supports-backdrop-filter:bg-background/80 flex w-full shrink-0 flex-col items-center gap-3 rounded-xl border px-3 py-3 shadow-xl backdrop-blur sm:w-[340px] sm:gap-4 sm:rounded-2xl sm:px-7 sm:py-6'>
              <div className='bg-background border-border relative flex aspect-square w-[min(52vw,180px)] items-center justify-center overflow-hidden rounded-xl border p-2 shadow-sm sm:w-[260px] sm:rounded-2xl'>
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
                            className='text-foreground hover:text-primary focus-visible:text-primary inline-block max-w-full truncate text-base font-semibold outline-none sm:text-lg'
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
                      <div className='bg-popover text-popover-foreground ring-border absolute top-full mt-2 rounded-md px-3 py-1.5 text-sm font-medium shadow-md ring-1'>
                        <span className='border-border bg-popover absolute top-0 left-1/2 size-2 -translate-x-1/2 -translate-y-1/2 rotate-45 border-t border-l' />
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
                    className='inline-flex h-7 items-center rounded-md px-2 text-sm font-semibold text-blue-600 underline-offset-4 hover:text-blue-700 hover:underline sm:h-8 dark:text-blue-400 dark:hover:text-blue-300'
                  >
                    {t('Contact')}
                  </a>
                ) : null}
              </div>
            </div>
          ) : null}

          <div className='bg-background/95 border-border/70 supports-backdrop-filter:bg-background/80 relative flex w-full shrink-0 flex-col rounded-xl border p-2.5 shadow-xl backdrop-blur sm:w-[270px] sm:rounded-2xl sm:p-4'>
            <button
              type='button'
              onClick={closeWidget}
              className='text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:ring-primary/30 absolute top-3 right-3 inline-flex size-8 items-center justify-center rounded-full outline-none focus-visible:ring-3'
              aria-label={t('Close')}
            >
              <X className='size-5' aria-hidden='true' />
            </button>
            <div className='flex items-stretch gap-1 pr-8 sm:flex-col sm:items-start sm:gap-2 sm:pr-7'>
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
                      'flex min-w-0 flex-1 items-center gap-2 rounded-lg px-2 py-2 text-left transition sm:min-w-[190px] sm:gap-3 sm:rounded-xl sm:px-3 sm:py-3',
                      active
                        ? 'bg-muted text-primary shadow-sm'
                        : 'text-foreground hover:bg-muted/60'
                    )}
                  >
                    <span
                      className={cn(
                        'flex size-8 shrink-0 items-center justify-center rounded-full bg-background sm:size-9',
                        channel.accentClassName
                      )}
                    >
                      {channel.icon}
                    </span>
                    <span className='flex min-w-0 flex-1 flex-col gap-0.5'>
                      <span className='truncate text-sm font-semibold sm:text-base'>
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
        className='border-border/70 bg-card/95 text-card-foreground hover:border-primary/40 hover:bg-accent focus-visible:ring-primary/30 supports-backdrop-filter:bg-card/85 flex size-12 touch-manipulation items-center justify-center rounded-full border p-0 shadow-lg backdrop-blur transition-[transform,background-color,border-color,box-shadow] outline-none focus-visible:ring-3 sm:h-auto sm:w-[4.25rem] sm:cursor-grab sm:touch-none sm:flex-col sm:gap-2 sm:rounded-3xl sm:px-3 sm:py-5 sm:shadow-xl sm:hover:-translate-x-0.5 sm:active:cursor-grabbing'
        aria-label={t('Contact Service')}
        aria-expanded={open}
      >
        <Headphones
          className='text-primary size-5 sm:size-7'
          strokeWidth={2}
          aria-hidden='true'
        />
        {isChineseLocale ? (
          <span className='hidden flex-col items-center text-xl leading-none font-semibold sm:flex'>
            {[...'联系客服'].map((char) => (
              <span key={char}>{char}</span>
            ))}
          </span>
        ) : (
          <span className='hidden text-center text-sm leading-tight font-semibold sm:block'>
            {t('Contact Service')}
          </span>
        )}
      </button>
    </div>
  )
}
