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
import { createFileRoute, redirect } from '@tanstack/react-router'
import z from 'zod'

import { Users } from '@/features/users'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

export const usersSearchSchema = z.object({
  page: z.number().optional().catch(1),
  pageSize: z.number().optional().catch(undefined),
  filter: z.string().optional().catch(''),
  status: z
    .array(z.enum(['-1', '1', '2']))
    .optional()
    .catch([]),
  role: z
    .array(z.enum(['1', '5', '10', '100']))
    .optional()
    .catch([]),
  group: z
    .union([z.string().transform((value) => [value]), z.array(z.string())])
    .optional()
    .catch([]),
  agent_id: z
    .union([z.string().transform((value) => [value]), z.array(z.string())])
    .optional()
    .catch([]),
})

export const Route = createFileRoute('/_authenticated/users/')({
  beforeLoad: () => {
    const { auth } = useAuthStore.getState()

    const canAccessUsers =
      auth.user?.role === ROLE.AGENT || (auth.user?.role ?? 0) >= ROLE.ADMIN
    if (!canAccessUsers) {
      throw redirect({
        to: '/403',
      })
    }
  },
  validateSearch: usersSearchSchema,
  component: Users,
})
