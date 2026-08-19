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
import { ROLE } from '@/lib/roles'

import { USER_ROLE, isUserDeleted } from '../constants'
import type { User } from '../types'

export type UserRowActionMode = 'full' | 'unassign-only' | 'hidden'

export function resolveUserRowActionMode(
  user: User,
  viewerRole?: number
): UserRowActionMode {
  const canManageTarget =
    viewerRole === ROLE.SUPER_ADMIN ||
    (viewerRole === ROLE.ADMIN && user.role === USER_ROLE.USER)
  if (!canManageTarget) return 'hidden'

  if (isUserDeleted(user)) {
    return user.role === USER_ROLE.USER && Boolean(user.agent_id)
      ? 'unassign-only'
      : 'hidden'
  }
  return 'full'
}
