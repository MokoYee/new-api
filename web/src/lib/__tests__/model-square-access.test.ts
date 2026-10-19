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
import { describe, expect, it } from 'vitest'

import { canAccessModelSquare } from '@/lib/nav-modules'

describe('canAccessModelSquare', () => {
  it('allows admins and explicitly granted common users', () => {
    expect(canAccessModelSquare({ id: 1, username: 'admin', role: 10 })).toBe(
      true
    )
    expect(
      canAccessModelSquare({
        id: 2,
        username: 'user',
        role: 1,
        permissions: { model_square_access: true },
      })
    ).toBe(true)
  })

  it('rejects anonymous, ungranted common users, and agents', () => {
    expect(canAccessModelSquare(null)).toBe(false)
    expect(canAccessModelSquare({ id: 2, username: 'user', role: 1 })).toBe(
      false
    )
    expect(
      canAccessModelSquare({
        id: 3,
        username: 'agent',
        role: 5,
        permissions: { model_square_access: true },
      })
    ).toBe(false)
  })

  it('does not depend on the module require-auth setting', () => {
    expect(
      canAccessModelSquare({
        id: 2,
        username: 'user',
        role: 1,
        permissions: { model_square_access: false },
      })
    ).toBe(false)
  })
})
