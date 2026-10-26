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
import { getRouteApi } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { Skeleton } from '@/components/ui/skeleton'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getMaterialLogQPMStats } from '../api'
import { buildMaterialLogFilterParams } from '../lib/utils'
import { StatBadge } from './common-logs-stats'

const route = getRouteApi('/_authenticated/usage-logs/$section')

export function MaterialLogsStats() {
  const { t } = useTranslation()
  const searchParams = route.useSearch()
  const filters = buildMaterialLogFilterParams(searchParams)
  const { data: stats, isLoading } = useQuery({
    queryKey: ['usage-logs-material-qpm', filters],
    queryFn: async () => {
      const result = requireServerSuccess(await getMaterialLogQPMStats(filters))
      return result.data
    },
    refetchInterval: 15_000,
  })

  if (isLoading) {
    return (
      <div className='flex flex-wrap items-center gap-2'>
        <Skeleton className='h-8 w-36 rounded-full' />
        <Skeleton className='h-8 w-36 rounded-full' />
      </div>
    )
  }

  return (
    <div className='flex flex-wrap items-center gap-2'>
      <StatBadge
        label={t('24h Peak QPM')}
        value={stats?.peak_24h ?? '—'}
        accent='bg-sky-500/70'
        className='h-8 rounded-full px-3 text-sm'
      />
      <StatBadge
        label={t('Current QPM')}
        value={stats?.current ?? '—'}
        accent='bg-rose-500/70'
        className='h-8 rounded-full px-3 text-sm'
      />
    </div>
  )
}
