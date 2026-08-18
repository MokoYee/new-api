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
import { HourglassIcon } from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'

import { TASK_STATUS } from '../constants'
import { LogCostDisplay } from './log-cost-display'

interface TaskCostDisplayProps {
  quota: number
  status: string
}

function isTaskCostPreConsumed(status: string): boolean {
  return status !== TASK_STATUS.SUCCESS && status !== TASK_STATUS.FAILURE
}

export function TaskCostDisplay(props: TaskCostDisplayProps) {
  const { t } = useTranslation()
  const preConsumed = isTaskCostPreConsumed(props.status)
  const preConsumedLabel = t('Pre-consumed')

  if (!preConsumed) {
    return <LogCostDisplay quota={props.quota} other={null} />
  }

  return (
    <TooltipProvider>
      <div className='inline-flex w-fit items-center gap-1'>
        <LogCostDisplay quota={props.quota} other={null} />
        <Tooltip>
          <TooltipTrigger
            render={
              <Badge
                variant='warning'
                className='h-6 min-w-6 cursor-help rounded-full px-1.5'
                role='img'
                aria-label={preConsumedLabel}
                tabIndex={0}
              />
            }
          >
            <HugeiconsIcon
              icon={HourglassIcon}
              strokeWidth={2}
              aria-hidden='true'
            />
          </TooltipTrigger>
          <TooltipContent>{preConsumedLabel}</TooltipContent>
        </Tooltip>
      </div>
    </TooltipProvider>
  )
}
