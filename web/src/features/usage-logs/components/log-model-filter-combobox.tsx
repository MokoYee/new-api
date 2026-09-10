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
import { Check, ChevronsUpDown } from 'lucide-react'
import { useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Button } from '@/components/ui/button'
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from '@/components/ui/command'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { getLogModelOptions } from '../api'

type LogModelFilterComboboxProps = {
  value?: string
  onValueChange: (value: string | undefined) => void
}

function compareLogModelOptions(left: string, right: string) {
  const leftUpper = /^[A-Z]/.test(left)
  const rightUpper = /^[A-Z]/.test(right)
  if (leftUpper !== rightUpper) return leftUpper ? 1 : -1
  return left.localeCompare(right)
}

export function LogModelFilterCombobox(props: LogModelFilterComboboxProps) {
  const { t } = useTranslation()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const [open, setOpen] = useState(false)
  const [searchValue, setSearchValue] = useState('')
  const triggerRef = useRef<HTMLButtonElement>(null)

  const drawerContainer = triggerRef.current?.closest<HTMLElement>(
    '[data-slot="drawer-content"]'
  )

  const { data } = useQuery({
    queryKey: ['log-model-options', userId],
    queryFn: async () => {
      const result = await getLogModelOptions()
      if (!result?.success) return []
      return result.data || []
    },
    enabled: userId != null,
    staleTime: 5 * 60 * 1000,
    gcTime: 30 * 60 * 1000,
  })

  const modelOptions = useMemo(() => {
    const options = new Set(Array.isArray(data) ? data : [])
    if (props.value) options.add(props.value)
    return [...options].sort(compareLogModelOptions)
  }, [data, props.value])

  const filteredOptions = useMemo(() => {
    const search = searchValue.trim().toLowerCase()
    if (!search) return modelOptions
    return modelOptions.filter((model) => model.toLowerCase().includes(search))
  }, [modelOptions, searchValue])

  const handleSelect = (model: string) => {
    props.onValueChange(model)
    setSearchValue('')
    setOpen(false)
  }

  const handleClear = () => {
    props.onValueChange(undefined)
    setSearchValue('')
    setOpen(false)
  }

  return (
    <div className='relative min-w-0'>
      <Popover
        open={open}
        onOpenChange={(nextOpen) => {
          setOpen(nextOpen)
          if (!nextOpen) setSearchValue('')
        }}
      >
        <PopoverTrigger
          render={
            <Button
              ref={triggerRef}
              type='button'
              variant='outline'
              role='combobox'
              aria-label={props.value || t('Model Name')}
              aria-expanded={open}
              className='border-input bg-background hover:bg-accent hover:text-accent-foreground data-popup-open:border-ring data-popup-open:ring-ring/20 h-8 w-full justify-between gap-2 px-3 text-sm font-normal shadow-xs data-popup-open:ring-[3px]'
            />
          }
        >
          <span
            className={cn(
              'min-w-0 flex-1 truncate text-left',
              !props.value && 'text-muted-foreground',
              props.value && 'pr-8'
            )}
            title={props.value || t('Model Name')}
          >
            {props.value || t('Model Name')}
          </span>
          <ChevronsUpDown className='text-muted-foreground size-3.5 shrink-0' />
        </PopoverTrigger>
        <PopoverContent
          portalContainer={drawerContainer ?? undefined}
          align='start'
          positionerClassName='z-[80]'
          className='w-[var(--anchor-width)] min-w-72 overflow-hidden p-0'
          onWheel={(event) => event.stopPropagation()}
          onTouchMove={(event) => event.stopPropagation()}
          onPointerDown={(event) => event.stopPropagation()}
        >
          <Command shouldFilter={false}>
            <CommandInput
              placeholder={t('Search models...')}
              value={searchValue}
              onValueChange={setSearchValue}
            />
            <CommandList className='max-h-72'>
              <CommandEmpty>{t('No models found')}</CommandEmpty>
              <CommandGroup>
                {props.value && (
                  <CommandItem onSelect={handleClear} className='gap-2'>
                    <Check className='size-4 shrink-0 opacity-0' />
                    <span className='text-muted-foreground min-w-0 flex-1 truncate'>
                      {t('All Models')}
                    </span>
                  </CommandItem>
                )}
                {filteredOptions.map((model) => (
                  <CommandItem
                    key={model}
                    value={model}
                    onSelect={() => handleSelect(model)}
                    className='gap-2'
                  >
                    <Check
                      className={cn(
                        'size-4 shrink-0',
                        props.value === model ? 'opacity-100' : 'opacity-0'
                      )}
                    />
                    <span className='min-w-0 flex-1 truncate' title={model}>
                      {model}
                    </span>
                  </CommandItem>
                ))}
              </CommandGroup>
            </CommandList>
          </Command>
        </PopoverContent>
      </Popover>
      {props.value && (
        <CopyButton
          value={props.value}
          className='absolute top-0 right-7 z-10 size-8 rounded-md'
          iconClassName='size-3.5'
          tooltip={t('Copy model name')}
          successTooltip={t('Copied!')}
          aria-label={t('Copy model name')}
        />
      )}
    </div>
  )
}
