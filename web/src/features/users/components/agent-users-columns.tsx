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
import type { ColumnDef } from '@tanstack/react-table'
import { useTranslation } from 'react-i18next'

import { BadgeCell } from '@/components/data-table'
import { GroupBadge } from '@/components/group-badge'
import { LongText } from '@/components/long-text'
import { StatusBadge } from '@/components/status-badge'
import { formatQuota, formatTimestamp } from '@/lib/format'

import { USER_STATUS, USER_STATUSES, isUserDeleted } from '../constants'
import type { User } from '../types'

export function useAgentUsersColumns(): ColumnDef<User>[] {
  const { t } = useTranslation()

  return [
    {
      accessorKey: 'username',
      header: t('Username'),
      cell: ({ row }) => (
        <div className='flex min-w-[160px] flex-col gap-0.5'>
          <LongText className='max-w-[180px] font-medium'>
            {row.original.username}
          </LongText>
          {row.original.display_name &&
            row.original.display_name !== row.original.username && (
              <LongText className='text-muted-foreground max-w-[180px] text-xs'>
                {row.original.display_name}
              </LongText>
            )}
        </div>
      ),
      enableHiding: false,
      size: 220,
      meta: { mobileTitle: true },
    },
    {
      accessorKey: 'status',
      header: t('Status'),
      cell: ({ row }) => {
        const statusConfig = isUserDeleted(row.original)
          ? USER_STATUSES[USER_STATUS.DELETED]
          : USER_STATUSES[row.original.status as keyof typeof USER_STATUSES]
        if (!statusConfig) return null
        return (
          <StatusBadge
            label={t(statusConfig.labelKey)}
            variant={statusConfig.variant}
            copyable={false}
          />
        )
      },
      enableSorting: false,
      size: 110,
      meta: { mobileBadge: true },
    },
    {
      accessorKey: 'group',
      header: t('Group'),
      cell: ({ row }) => (
        <BadgeCell>
          <GroupBadge group={row.original.group} />
        </BadgeCell>
      ),
      size: 140,
      meta: { mobileOrder: 20 },
    },
    {
      accessorKey: 'quota',
      header: t('Balance'),
      cell: ({ row }) => (
        <span className='font-mono text-sm tabular-nums'>
          {formatQuota(row.original.quota)}
        </span>
      ),
      size: 150,
      meta: { mobileOrder: 30 },
    },
    {
      accessorKey: 'used_quota',
      header: t('Total Usage'),
      cell: ({ row }) => (
        <span className='font-mono text-sm tabular-nums'>
          {formatQuota(row.original.used_quota)}
        </span>
      ),
      enableSorting: false,
      size: 150,
      meta: { mobileOrder: 40 },
    },
    {
      accessorKey: 'request_count',
      header: t('Requests'),
      cell: ({ row }) => (
        <span className='font-mono text-sm tabular-nums'>
          {row.original.request_count.toLocaleString()}
        </span>
      ),
      enableSorting: false,
      size: 120,
      meta: { mobileOrder: 50 },
    },
    {
      accessorKey: 'created_at',
      header: t('Created At'),
      cell: ({ row }) => (
        <span className='text-muted-foreground text-sm'>
          {row.original.created_at
            ? formatTimestamp(row.original.created_at)
            : '-'}
        </span>
      ),
      size: 180,
      meta: { mobileHidden: true },
    },
    {
      accessorKey: 'last_login_at',
      header: t('Last Login'),
      cell: ({ row }) => (
        <span className='text-muted-foreground text-sm'>
          {row.original.last_login_at
            ? formatTimestamp(row.original.last_login_at)
            : '-'}
        </span>
      ),
      size: 180,
      meta: { mobileHidden: true },
    },
  ]
}
