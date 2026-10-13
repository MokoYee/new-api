/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.
*/
import { afterEach, describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { getIntradayUsageStats } from '../intraday-api'

describe('intraday usage statistics request', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  test('sends the selected username and channel id together', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true },
    })

    await getIntradayUsageStats({
      group_by: 'user',
      username: 'alice',
      channel_id: 42,
    })

    expect(get).toHaveBeenCalledWith(
      '/api/usage-stats/intraday/user?group_by=user&username=alice&channel_id=42',
      { skipBusinessError: true, skipErrorHandler: true }
    )
  })
})
