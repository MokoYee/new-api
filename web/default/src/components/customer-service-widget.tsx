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
import { useMemo, useState } from 'react'
import type { ReactNode } from 'react'
import { Headphones } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { IconTelegram, IconWhatsapp } from '@/assets/brand-icons'
import {
  DEFAULT_CUSTOMER_SERVICE_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { cn } from '@/lib/utils'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '@/components/ui/dialog'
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
  const { t } = useTranslation()
  const { copiedText, copyToClipboard } = useCopyToClipboard({
    notify: false,
  })
  const [open, setOpen] = useState(false)
  const [selectedId, setSelectedId] =
    useState<CustomerServiceChannel['id']>('telegram')
  const { workTime, channels } = useCustomerServiceChannels()

  if (channels.length === 0) return null

  const selected =
    channels.find((channel) => channel.id === selectedId) ?? channels[0]

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger
        render={
          <button
            type='button'
            className={cn(
              'fixed right-3 top-[58%] z-40 flex w-[3.75rem] flex-col items-center gap-2 rounded-3xl px-3 py-4 text-white shadow-lg outline-none transition hover:-translate-y-0.5 focus-visible:ring-3 focus-visible:ring-primary/30 sm:right-5 sm:w-[4.25rem]',
              'bg-gradient-to-b from-blue-600 via-blue-500 to-indigo-300'
            )}
            aria-label={t('Contact Service')}
          />
        }
      >
        <Headphones className='size-7' strokeWidth={2} aria-hidden='true' />
        <span className='text-center text-sm font-semibold leading-tight sm:text-base'>
          {t('Contact Service')}
        </span>
      </DialogTrigger>
      <DialogContent className='max-w-[min(760px,calc(100vw-1.5rem))] overflow-hidden p-0 sm:max-w-3xl'>
        <DialogHeader className='sr-only'>
          <DialogTitle>{t('Contact Service')}</DialogTitle>
          <DialogDescription>
            {t('Choose a channel to contact customer service.')}
          </DialogDescription>
        </DialogHeader>
        <div className='grid min-w-0 gap-0 md:grid-cols-[minmax(0,0.9fr)_minmax(0,1fr)]'>
          <div className='flex min-w-0 flex-col items-center justify-center gap-4 border-b bg-gradient-to-br from-background via-background to-primary/5 p-6 md:border-r md:border-b-0 md:p-8'>
            <div className='border-primary/70 bg-background flex aspect-square w-full max-w-[230px] items-center justify-center overflow-hidden rounded-2xl border p-3 shadow-sm'>
              <img
                src={selected.qrCodeUrl}
                alt={`${selected.name} ${t('QR code')}`}
                className='size-full rounded-xl object-contain'
                loading='lazy'
              />
            </div>
            <div className='min-w-0 text-center'>
              {selected.label ? (
                <Tooltip>
                  <TooltipTrigger
                    render={
                      <button
                        type='button'
                        className='text-foreground inline-block max-w-full truncate text-lg font-medium outline-none hover:text-primary focus-visible:text-primary'
                        onClick={() => copyToClipboard(selected.label ?? '')}
                      />
                    }
                  >
                    {selected.label}
                  </TooltipTrigger>
                  <TooltipContent>
                    <p>
                      {copiedText === selected.label
                        ? t('Copied')
                        : t('Click to copy')}
                    </p>
                  </TooltipContent>
                </Tooltip>
              ) : null}
              {selected.contactUrl ? (
                <a
                  href={selected.contactUrl}
                  target='_blank'
                  rel='noopener noreferrer'
                  className={cn(
                    'text-primary inline-flex h-8 items-center rounded-md px-2 text-sm font-medium hover:underline',
                    selected.label && 'mt-2'
                  )}
                >
                  {t('Contact')}
                </a>
              ) : null}
            </div>
          </div>

          <div className='min-w-0 p-5 sm:p-7'>
            <div className='space-y-2'>
              {channels.map((channel) => {
                const active = channel.id === selected.id
                return (
                  <button
                    key={channel.id}
                    type='button'
                    onClick={() => setSelectedId(channel.id)}
                    className={cn(
                      'group flex min-w-0 w-full items-center gap-3 rounded-lg px-3 py-3 text-left transition',
                      active
                        ? 'bg-primary/10 text-primary'
                        : 'hover:bg-muted/70 text-foreground'
                    )}
                  >
                    <span
                      className={cn(
                        'flex size-8 shrink-0 items-center justify-center rounded-full bg-muted',
                        channel.accentClassName
                      )}
                    >
                      {channel.icon}
                    </span>
                    <span className='min-w-0 flex-1 truncate text-base font-semibold sm:text-lg'>
                      {channel.name}
                    </span>
                    {workTime ? (
                      <span className='text-muted-foreground shrink-0 text-sm sm:text-base'>
                        ({workTime})
                      </span>
                    ) : null}
                  </button>
                )
              })}
            </div>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  )
}
