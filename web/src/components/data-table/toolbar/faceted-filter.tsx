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
import type { Column } from '@tanstack/react-table'
import { defaultFilter } from 'cmdk'
import { Check as CheckIcon, PlusCircle as PlusCircledIcon } from 'lucide-react'
import * as React from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandSeparator,
} from '@/components/ui/command'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import { Separator } from '@/components/ui/separator'
import { cn } from '@/lib/utils'

type DataTableFacetedFilterProps<TData, TValue> = {
  column?: Column<TData, TValue>
  title?: string
  options: {
    label: string
    value: string
    icon?: React.ComponentType<{ className?: string }>
    iconNode?: React.ReactNode
    count?: number
  }[]
  /** Enable single select mode (only one option can be selected at a time) */
  singleSelect?: boolean
}

function DataTableFacetedFilterInner<TData, TValue>({
  column,
  title,
  options,
  singleSelect = false,
}: DataTableFacetedFilterProps<TData, TValue>) {
  const { t } = useTranslation()
  const facets = column?.getFacetedUniqueValues()
  const filterValue = column?.getFilterValue() as string[] | undefined
  const selectedValues = React.useMemo(
    () => new Set(filterValue),
    [filterValue]
  )
  const [search, setSearch] = React.useState('')
  const [committedSearch, setCommittedSearch] = React.useState('')
  const inputRef = React.useRef<HTMLInputElement>(null)
  const isComposingRef = React.useRef(false)
  // 输入立即回显；匹配和列表渲染可让位于后续输入，中文组词期间保留原候选。
  const deferredSearch = React.useDeferredValue(committedSearch)
  const localizedOptions = React.useMemo(
    () =>
      options.map((option) => ({
        ...option,
        label: t(option.label),
        count:
          typeof option.count === 'number'
            ? option.count
            : facets?.get(option.value) || undefined,
      })),
    [options, t, facets]
  )
  const matchingOptions = React.useMemo(() => {
    if (!deferredSearch) return localizedOptions

    // 复用原模糊匹配评分，由 React 更新顺序，避免搜索库逐字同步搬动 DOM 节点。
    return localizedOptions
      .map((option) => ({
        option,
        score: defaultFilter(
          option.label + (option.count ?? ''),
          deferredSearch
        ),
      }))
      .filter((match) => match.score > 0)
      .sort((a, b) => b.score - a.score)
      .map((match) => match.option)
  }, [localizedOptions, deferredSearch])

  const handleOptionSelect = React.useCallback(
    (optionValue: string) => {
      // WARNING: 延迟结果尚未追上输入时，不允许误选上一轮候选项。
      if (
        isComposingRef.current ||
        inputRef.current?.value !== deferredSearch
      ) {
        return
      }

      const nextSelectedValues = getNextSelectedValues(
        selectedValues,
        optionValue,
        singleSelect
      )
      column?.setFilterValue(
        nextSelectedValues.length ? nextSelectedValues : undefined
      )
    },
    [column, deferredSearch, selectedValues, singleSelect]
  )

  // 输入回显时复用候选节点，只有匹配结果或选中状态变化才重新生成列表。
  const optionItems = React.useMemo(
    () =>
      matchingOptions.map((option) => {
        const isSelected = selectedValues.has(option.value)
        return (
          <CommandItem
            key={option.value}
            value={`option:${option.value}`}
            onSelect={() => handleOptionSelect(option.value)}
          >
            <div
              className={cn(
                'border-primary flex size-4 items-center justify-center rounded-sm border',
                isSelected
                  ? 'bg-primary text-primary-foreground'
                  : 'opacity-50 [&_svg]:invisible'
              )}
            >
              <CheckIcon className='text-background h-4 w-4' />
            </div>
            {option.iconNode && (
              <span className='text-muted-foreground flex size-4 items-center justify-center'>
                {option.iconNode}
              </span>
            )}
            {!option.iconNode && option.icon && (
              <option.icon className='text-muted-foreground size-4' />
            )}
            <span className='min-w-0 flex-1 truncate' title={option.label}>
              {option.label}
            </span>
            {typeof option.count === 'number' && (
              <span className='text-muted-foreground ms-auto flex h-4 min-w-4 items-center justify-center font-mono text-xs'>
                {option.count}
              </span>
            )}
          </CommandItem>
        )
      }),
    [matchingOptions, selectedValues, handleOptionSelect]
  )
  const clearLabel = t('Clear filters')
  const showClearFilters =
    selectedValues.size > 0 &&
    (!deferredSearch || defaultFilter(clearLabel, deferredSearch) > 0)

  return (
    <Popover
      onOpenChange={(open) => {
        if (!open) {
          isComposingRef.current = false
          setSearch('')
          setCommittedSearch('')
        }
      }}
    >
      <PopoverTrigger
        render={
          <Button variant='outline' size='sm' className='h-8 border-dashed' />
        }
      >
        <PlusCircledIcon className='size-4' />
        {title}
        {selectedValues?.size > 0 && (
          <>
            <Separator orientation='vertical' className='mx-2 h-4' />
            <Badge
              variant='secondary'
              className='rounded-sm px-1 font-normal lg:hidden'
            >
              {selectedValues.size}
            </Badge>
            <div className='hidden space-x-1 lg:flex'>
              {selectedValues.size > 2 ? (
                <Badge
                  variant='secondary'
                  className='rounded-sm px-1 font-normal'
                >
                  {selectedValues.size} {t('selected')}
                </Badge>
              ) : (
                options
                  .filter((option) => selectedValues.has(option.value))
                  .map((option) => (
                    <Badge
                      variant='secondary'
                      key={option.value}
                      className='rounded-sm px-1 font-normal'
                    >
                      {t(option.label)}
                    </Badge>
                  ))
              )}
            </div>
          </>
        )}
      </PopoverTrigger>
      <PopoverContent
        className='max-h-(--available-height) max-w-[360px] min-w-[200px] overflow-hidden p-0'
        align='start'
      >
        <Command
          label={title}
          shouldFilter={false}
          className='min-h-0'
          onKeyDown={(event) => {
            if (event.key === 'Enter' && search !== deferredSearch) {
              event.preventDefault()
            }
          }}
        >
          <CommandInput
            ref={inputRef}
            placeholder={title}
            value={search}
            className='text-base md:text-sm'
            onValueChange={(value) => {
              setSearch(value)
              if (!isComposingRef.current) setCommittedSearch(value)
            }}
            onCompositionStart={() => {
              isComposingRef.current = true
            }}
            onKeyDown={(event) => {
              // 保留输入法回车确认候选字的默认行为，只阻止列表处理这次回车。
              if (isComposingRef.current && event.key === 'Enter') {
                event.stopPropagation()
              }
            }}
            onCompositionEnd={(event) => {
              isComposingRef.current = false
              setSearch(event.currentTarget.value)
              setCommittedSearch(event.currentTarget.value)
            }}
          />
          <CommandList className='max-h-[min(18rem,calc(var(--available-height)-3rem))] min-h-0 overscroll-contain'>
            <CommandEmpty>{t('No results found.')}</CommandEmpty>
            <CommandGroup>{optionItems}</CommandGroup>
            {showClearFilters && (
              <>
                <CommandSeparator />
                <CommandGroup>
                  <CommandItem
                    value='clear'
                    onSelect={() => column?.setFilterValue(undefined)}
                    className='justify-center text-center'
                  >
                    {clearLabel}
                  </CommandItem>
                </CommandGroup>
              </>
            )}
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  )
}

export const DataTableFacetedFilter = React.memo(
  DataTableFacetedFilterInner
) as typeof DataTableFacetedFilterInner

function getNextSelectedValues(
  selectedValues: Set<string>,
  optionValue: string,
  singleSelect: boolean
): string[] {
  if (singleSelect) {
    return selectedValues.has(optionValue) ? [] : [optionValue]
  }

  const nextSelectedValues = new Set(selectedValues)
  if (nextSelectedValues.has(optionValue)) {
    nextSelectedValues.delete(optionValue)
  } else {
    nextSelectedValues.add(optionValue)
  }

  return [...nextSelectedValues]
}
