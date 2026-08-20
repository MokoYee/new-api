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
import { describe, expect, it } from 'bun:test'

import { ROLE } from '@/lib/roles'

import type { User } from '../../types'
import { resolveUserRowActionMode } from '../user-row-action-access'

function createUser(overrides: Partial<User> = {}): User {
  return {
    id: 10,
    username: 'managed-user',
    display_name: 'Managed User',
    role: ROLE.USER,
    status: 1,
    quota: 0,
    used_quota: 0,
    request_count: 0,
    group: 'default',
    created_at: 1,
    ...overrides,
  }
}

describe('resolveUserRowActionMode', () => {
  it('allows only unassignment for a deleted user that still belongs to an agent', () => {
    const user = createUser({ agent_id: 25, DeletedAt: '2026-08-19' })

    expect(resolveUserRowActionMode(user, ROLE.ADMIN)).toBe('unassign-only')
  })

  it('hides actions for a deleted user without an agent assignment', () => {
    const user = createUser({ agent_id: 0, DeletedAt: '2026-08-19' })

    expect(resolveUserRowActionMode(user, ROLE.ADMIN)).toBe('hidden')
  })

  it('allows only the super administrator to operate an agent account', () => {
    const agent = createUser({ role: ROLE.AGENT })

    expect(resolveUserRowActionMode(agent, ROLE.ADMIN)).toBe('hidden')
    expect(resolveUserRowActionMode(agent, ROLE.SUPER_ADMIN)).toBe('full')
  })

  it('allows an administrator to operate only common users', () => {
    const commonUser = createUser({ role: ROLE.USER })
    const administrator = createUser({ role: ROLE.ADMIN })
    const root = createUser({ role: ROLE.SUPER_ADMIN })

    expect(resolveUserRowActionMode(commonUser, ROLE.ADMIN)).toBe('full')
    expect(resolveUserRowActionMode(administrator, ROLE.ADMIN)).toBe('hidden')
    expect(resolveUserRowActionMode(root, ROLE.ADMIN)).toBe('hidden')
  })

  it('hides actions until the current operator role is known', () => {
    expect(resolveUserRowActionMode(createUser())).toBe('hidden')
  })
})
