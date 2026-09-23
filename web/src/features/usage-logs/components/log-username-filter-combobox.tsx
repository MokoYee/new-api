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
import { useMemo, useRef, useState, type CompositionEvent } from 'react'
import { useTranslation } from 'react-i18next'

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
import { useDebounce } from '@/hooks/use-debounce'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { getAgentManagedUsers, searchUsers } from '../../users/api'
import { getUsageStatsUserOptions } from '../api'

type LogUsernameFilterComboboxProps = {
  value?: string
  onValueChange: (value: string | undefined, userId?: number) => void
  dataScope?: 'all' | 'managed' | 'analytics'
}

const usernameSearchDebounceMs = 400

function formatUsernameOptionLabel(
  username: string,
  displayName: string
): string {
  const normalizedDisplayName = displayName.trim()
  if (
    !normalizedDisplayName ||
    normalizedDisplayName.toLowerCase() === username.toLowerCase()
  ) {
    return username
  }
  return `${username} (${normalizedDisplayName})`
}

export function LogUsernameFilterCombobox(
  props: LogUsernameFilterComboboxProps
) {
  const { t } = useTranslation()
  const currentUser = useAuthStore((state) => state.auth.user)
  const [open, setOpen] = useState(false)
  const [searchValue, setSearchValue] = useState('')
  const [pendingSearchValue, setPendingSearchValue] = useState('')
  const isComposingRef = useRef(false)
  const triggerRef = useRef<HTMLButtonElement>(null)

  const currentKeyword = searchValue.trim()
  const drawerContainer = triggerRef.current?.closest<HTMLElement>(
    '[data-slot="drawer-content"]'
  )
  const keyword = useDebounce(
    pendingSearchValue,
    usernameSearchDebounceMs
  ).trim()
  const dataScope = props.dataScope ?? 'all'
  const shouldQuery =
    open &&
    keyword === currentKeyword &&
    (dataScope === 'managed' || keyword.length > 0)
  const { data } = useQuery({
    queryKey: [
      'log-username-options',
      currentUser?.id,
      currentUser?.role,
      currentUser?.permissions?.analytics_scope,
      dataScope,
      keyword,
    ],
    queryFn: async () => {
      if (dataScope === 'analytics') return getUsageStatsUserOptions(keyword)
      const result =
        dataScope === 'managed'
          ? await getAgentManagedUsers({ keyword, p: 1, page_size: 20 })
          : await searchUsers({ keyword, p: 1, page_size: 20 })
      if (!result?.success) return []
      return result.data?.items || []
    },
    enabled: shouldQuery,
    staleTime: 60 * 1000,
    retry: false,
  })

  const usernameOptions = useMemo(() => {
    const seen = new Set<string>()
    const stableData = keyword === currentKeyword ? data : undefined
    const options: { value: string; label: string; userId?: number }[] = []
    const currentUsername = String(currentUser?.username || '').trim()
    if (
      dataScope === 'managed' &&
      currentUsername &&
      currentUsername.toLowerCase().includes(keyword.toLowerCase())
    ) {
      seen.add(currentUsername)
      options.push({
        value: currentUsername,
        userId: currentUser?.id,
        label: formatUsernameOptionLabel(
          currentUsername,
          String(currentUser?.display_name || '')
        ),
      })
    }
    for (const user of stableData || []) {
      const username = String(user.username || '').trim()
      if (!username || seen.has(username)) continue
      seen.add(username)
      const displayName = String(user.display_name || '').trim()
      options.push({
        value: username,
        userId: Number(user.id) || undefined,
        label: formatUsernameOptionLabel(username, displayName),
      })
    }
    if (props.value && !seen.has(props.value)) {
      options.unshift({ value: props.value, label: props.value })
    }
    return options
  }, [currentKeyword, currentUser, data, dataScope, keyword, props.value])

  const handleSelect = (username: string, userId?: number) => {
    props.onValueChange(username, userId)
    setSearchValue('')
    setPendingSearchValue('')
    setOpen(false)
  }

  const handleClear = () => {
    props.onValueChange(undefined)
    setSearchValue('')
    setPendingSearchValue('')
    setOpen(false)
  }

  const handleSearchChange = (value: string) => {
    setSearchValue(value)
    if (!isComposingRef.current) {
      setPendingSearchValue(value)
    }
  }

  const handleCompositionStart = () => {
    isComposingRef.current = true
  }

  const handleCompositionEnd = (event: CompositionEvent<HTMLInputElement>) => {
    isComposingRef.current = false
    const value = event.currentTarget.value
    setSearchValue(value)
    setPendingSearchValue(value)
  }

  return (
    <Popover
      open={open}
      onOpenChange={(nextOpen) => {
        setOpen(nextOpen)
        if (!nextOpen) {
          isComposingRef.current = false
          setSearchValue('')
          setPendingSearchValue('')
        }
      }}
    >
      <PopoverTrigger
        render={
          <Button
            ref={triggerRef}
            type='button'
            variant='outline'
            role='combobox'
            aria-label={props.value || t('Username')}
            aria-expanded={open}
            className='border-input bg-background hover:bg-accent hover:text-accent-foreground data-popup-open:border-ring data-popup-open:ring-ring/20 h-8 w-full justify-between gap-2 px-3 text-sm font-normal shadow-xs data-popup-open:ring-[3px]'
          />
        }
      >
        <span
          className={cn(
            'min-w-0 flex-1 truncate text-left',
            !props.value && 'text-muted-foreground'
          )}
          title={props.value || t('Username')}
        >
          {props.value || t('Username')}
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
            placeholder={t('Search usernames...')}
            value={searchValue}
            onValueChange={handleSearchChange}
            onCompositionStart={handleCompositionStart}
            onCompositionEnd={handleCompositionEnd}
          />
          <CommandList className='max-h-72'>
            <CommandEmpty>{t('No users found')}</CommandEmpty>
            <CommandGroup>
              {props.value && (
                <CommandItem onSelect={handleClear} className='gap-2'>
                  <Check className='size-4 shrink-0 opacity-0' />
                  <span className='text-muted-foreground min-w-0 flex-1 truncate'>
                    {t('All Users')}
                  </span>
                </CommandItem>
              )}
              {usernameOptions.map((user) => (
                <CommandItem
                  key={user.value}
                  value={user.value}
                  onSelect={() => handleSelect(user.value, user.userId)}
                  className='gap-2'
                >
                  <Check
                    className={cn(
                      'size-4 shrink-0',
                      props.value === user.value ? 'opacity-100' : 'opacity-0'
                    )}
                  />
                  <span className='min-w-0 flex-1 truncate' title={user.label}>
                    {user.label}
                  </span>
                </CommandItem>
              ))}
            </CommandGroup>
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  )
}
