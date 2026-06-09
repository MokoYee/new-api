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
import { CalendarDays } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import dayjs from '@/lib/dayjs'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'

interface UsageStatsDateRangePickerProps {
  start?: Date
  end?: Date
  onChange: (range: { start?: Date; end?: Date }) => void
  className?: string
}

type UsageStatsDatePreset =
  | 'yesterday'
  | '7d'
  | '30d'
  | 'this_month'
  | 'last_month'

type UsageStatsDateInstance = ReturnType<typeof dayjs>

type UsageStatsDateRange = {
  start: UsageStatsDateInstance
  end: UsageStatsDateInstance
}

function toDateValue(date?: Date): string {
  return date ? dayjs(date).format('YYYY-MM-DD') : ''
}

function parseDateValue(value: string, endOfDay = false): Date | undefined {
  if (!value) return undefined
  const match = value.match(/^(\d{4})-(\d{2})-(\d{2})$/)
  if (!match) return undefined

  const [, yearText, monthText, dayText] = match
  const date = new Date(
    Number(yearText),
    Number(monthText) - 1,
    Number(dayText),
    endOfDay ? 23 : 0,
    endOfDay ? 59 : 0,
    endOfDay ? 59 : 0,
    endOfDay ? 999 : 0
  )

  if (Number.isNaN(date.getTime())) return undefined
  if (
    date.getFullYear() !== Number(yearText) ||
    date.getMonth() !== Number(monthText) - 1 ||
    date.getDate() !== Number(dayText)
  ) {
    return undefined
  }

  return date
}

function startOfDate(value: string) {
  return parseDateValue(value, false)
}

function endOfDate(value: string) {
  return parseDateValue(value, true)
}

function buildRange(
  start: UsageStatsDateInstance,
  end: UsageStatsDateInstance
) {
  return {
    start: start.startOf('day').toDate(),
    end: end.endOf('day').toDate(),
  }
}

function clampDateValue(value: string, maxDate: string) {
  if (!value) return value
  return value > maxDate ? maxDate : value
}

export function UsageStatsDateRangePicker({
  start,
  end,
  onChange,
  className,
}: UsageStatsDateRangePickerProps) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [draftStart, setDraftStart] = useState(toDateValue(start))
  const [draftEnd, setDraftEnd] = useState(toDateValue(end))

  const yesterday = dayjs().subtract(1, 'day')
  const maxDate = yesterday.format('YYYY-MM-DD')
  const thisMonthAvailable = !yesterday.isBefore(dayjs().startOf('month'), 'day')

  const label = useMemo(() => {
    if (!start && !end) return t('Date Range')
    const startText = start ? dayjs(start).format('YYYY-MM-DD') : '-'
    const endText = end ? dayjs(end).format('YYYY-MM-DD') : '-'
    return `${startText} ~ ${endText}`
  }, [end, start, t])

  const handleOpenChange = (nextOpen: boolean) => {
    if (nextOpen) {
      setDraftStart(toDateValue(start))
      setDraftEnd(toDateValue(end))
    }
    setOpen(nextOpen)
  }

  const updateDraftStart = (value: string) => {
    const nextValue = clampDateValue(value, maxDate)
    const nextEnd =
      draftEnd && nextValue && draftEnd < nextValue ? nextValue : draftEnd
    setDraftStart(nextValue)
    setDraftEnd(nextEnd)
  }

  const updateDraftEnd = (value: string) => {
    const nextValue = clampDateValue(value, maxDate)
    const nextStart =
      draftStart && nextValue && draftStart > nextValue ? nextValue : draftStart
    setDraftStart(nextStart)
    setDraftEnd(nextValue)
  }

  const applyDraft = () => {
    const normalizedStart = clampDateValue(draftStart, maxDate)
    const normalizedEnd = clampDateValue(draftEnd, maxDate)

    onChange({
      start: startOfDate(normalizedStart),
      end: endOfDate(normalizedEnd),
    })
    setOpen(false)
  }

  const applyPreset = (kind: UsageStatsDatePreset) => {
    const presets: Record<UsageStatsDatePreset, UsageStatsDateRange> = {
      yesterday: {
        start: yesterday,
        end: yesterday,
      },
      '7d': {
        start: yesterday.subtract(6, 'day'),
        end: yesterday,
      },
      '30d': {
        start: yesterday.subtract(29, 'day'),
        end: yesterday,
      },
      this_month: {
        start: dayjs().startOf('month'),
        end: yesterday,
      },
      last_month: {
        start: dayjs().subtract(1, 'month').startOf('month'),
        end: dayjs().subtract(1, 'month').endOf('month'),
      },
    }
    const range = buildRange(presets[kind].start, presets[kind].end)
    setDraftStart(toDateValue(range.start))
    setDraftEnd(toDateValue(range.end))
    onChange(range)
    setOpen(false)
  }

  return (
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverTrigger
        render={
          <Button
            type='button'
            variant='outline'
            className={cn(
              'w-full justify-start gap-2 px-2.5 text-sm leading-5 font-normal tabular-nums',
              !start && !end && 'text-muted-foreground',
              className
            )}
          />
        }
      >
        <CalendarDays className='text-muted-foreground size-4 shrink-0' />
        <span className='truncate'>{label}</span>
      </PopoverTrigger>
      <PopoverContent
        align='start'
        className='w-[min(420px,calc(100vw-2rem))] p-3'
      >
        <div className='space-y-3'>
          <div className='grid gap-2 sm:grid-cols-[1fr_auto_1fr] sm:items-end'>
            <div className='space-y-1.5'>
              <div className='text-muted-foreground text-xs'>
                {t('Start')}
              </div>
              <Input
                type='date'
                value={draftStart}
                max={draftEnd || maxDate}
                onChange={(e) => updateDraftStart(e.target.value)}
                className='h-8 text-sm leading-5 tabular-nums'
              />
            </div>
            <span className='text-muted-foreground hidden pb-2 text-xs sm:block'>
              ~
            </span>
            <div className='space-y-1.5'>
              <div className='text-muted-foreground text-xs'>
                {t('End')}
              </div>
              <Input
                type='date'
                value={draftEnd}
                min={draftStart || undefined}
                max={maxDate}
                onChange={(e) => updateDraftEnd(e.target.value)}
                className='h-8 text-sm leading-5 tabular-nums'
              />
            </div>
          </div>

          <div className='flex flex-wrap gap-1.5'>
            <Button
              type='button'
              variant='secondary'
              size='sm'
              className='h-7 flex-1 px-2 text-xs'
              onClick={() => applyPreset('yesterday')}
            >
              {t('Yesterday')}
            </Button>
            <Button
              type='button'
              variant='secondary'
              size='sm'
              className='h-7 flex-1 px-2 text-xs'
              onClick={() => applyPreset('7d')}
            >
              {t('7 Days')}
            </Button>
            <Button
              type='button'
              variant='secondary'
              size='sm'
              className='h-7 flex-1 px-2 text-xs'
              onClick={() => applyPreset('30d')}
            >
              {t('30 Days')}
            </Button>
            <Button
              type='button'
              variant='secondary'
              size='sm'
              className='h-7 flex-1 px-2 text-xs'
              disabled={!thisMonthAvailable}
              onClick={() => applyPreset('this_month')}
            >
              {t('This Month')}
            </Button>
            <Button
              type='button'
              variant='secondary'
              size='sm'
              className='h-7 flex-1 px-2 text-xs'
              onClick={() => applyPreset('last_month')}
            >
              {t('Last Month')}
            </Button>
          </div>

          <div className='flex justify-end'>
            <Button size='sm' className='h-8' onClick={applyDraft}>
              {t('Confirm')}
            </Button>
          </div>
        </div>
      </PopoverContent>
    </Popover>
  )
}
