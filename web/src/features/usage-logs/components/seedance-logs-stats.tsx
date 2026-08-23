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
import { useTranslation } from 'react-i18next'

import { formatLogQuota } from '@/lib/format'

import type { SeedanceTaskSummary } from '../types'
import { useUsageLogsContext } from './usage-logs-provider'

function Stat(props: { label: string; value: string | number }) {
  return (
    <span className='border-border/60 bg-muted/25 inline-flex h-7 items-center gap-1.5 rounded-md border px-2.5 text-xs'>
      <span className='text-muted-foreground'>{props.label}</span>
      <span className='text-foreground/90 font-mono font-semibold tabular-nums'>
        {props.value}
      </span>
    </span>
  )
}

export function SeedanceLogsStats(props: { summary?: SeedanceTaskSummary }) {
  const { t } = useTranslation()
  const { sensitiveVisible } = useUsageLogsContext()
  const summary = props.summary

  return (
    <div className='flex flex-wrap items-center gap-2'>
      <Stat label={t('Total')} value={summary?.total_count ?? 0} />
      <Stat label={t('Success')} value={summary?.success_count ?? 0} />
      <Stat label={t('Failed')} value={summary?.failure_count ?? 0} />
      <Stat
        label={t('Total Cost')}
        value={
          sensitiveVisible ? formatLogQuota(summary?.total_quota ?? 0) : '••••'
        }
      />
      <Stat
        label={t('Total Token Count')}
        value={(summary?.total_tokens ?? 0).toLocaleString()}
      />
    </div>
  )
}
