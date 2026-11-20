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
import assert from 'node:assert/strict'

import { afterEach, describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  buildSeedanceLogSearchKey,
  fetchLogsByCategory,
  getDefaultSeedanceTimeRange,
} from '../utils'

afterEach(() => vi.restoreAllMocks())

describe('Seedance log search', () => {
  test('defaults to the current calendar day', () => {
    const { start, end } = getDefaultSeedanceTimeRange()

    assert.equal(start.getHours(), 0)
    assert.equal(start.getMinutes(), 0)
    assert.equal(start.getSeconds(), 0)
    assert.equal(end.getHours(), 23)
    assert.equal(end.getMinutes(), 59)
    assert.equal(end.getSeconds(), 59)
    assert.equal(start.toDateString(), end.toDateString())
  })

  test('treats an omitted first page as page one', () => {
    const base = { startTime: 1000, endTime: 2000, model: 'seedance' }

    assert.equal(
      buildSeedanceLogSearchKey(base),
      buildSeedanceLogSearchKey({ ...base, page: 1 })
    )
    assert.notEqual(
      buildSeedanceLogSearchKey(base),
      buildSeedanceLogSearchKey({ ...base, status: 'SUCCESS' })
    )
  })

  test('changes the search key when the upstream task ID changes or is cleared', () => {
    const base = { filter: 'public-task', upstreamTaskId: 'provider-task-1' }

    expect(buildSeedanceLogSearchKey(base)).not.toBe(
      buildSeedanceLogSearchKey({ ...base, upstreamTaskId: 'provider-task-2' })
    )
    expect(buildSeedanceLogSearchKey(base)).not.toBe(
      buildSeedanceLogSearchKey({ ...base, upstreamTaskId: undefined })
    )
  })

  test.each(['all', 'self', 'managed'] as const)(
    'sends the upstream task ID only for the administrator scope (%s)',
    async (dataScope) => {
      const get = vi.spyOn(api, 'get').mockResolvedValue({
        data: { success: true, data: { items: [], total: 0 } },
      })

      await fetchLogsByCategory({
        logCategory: 'video',
        dataScope,
        page: 1,
        pageSize: 20,
        searchParams: {
          filter: 'public-task',
          upstreamTaskId: 'provider/task?part=1&n=2',
        },
        columnFilters: [],
      })

      const request = new URL(
        String(get.mock.calls[0]?.[0]),
        'https://gateway.test'
      )
      expect(request.searchParams.get('task_id')).toBe('public-task')
      expect(request.searchParams.get('upstream_task_id')).toBe(
        dataScope === 'all' ? 'provider/task?part=1&n=2' : null
      )
    }
  )

  test('sends the request ID filter for video logs', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { items: [], total: 0 } },
    })

    await fetchLogsByCategory({
      logCategory: 'video',
      dataScope: 'self',
      page: 1,
      pageSize: 20,
      searchParams: { requestId: 'request-video-1' },
      columnFilters: [],
    })

    const request = new URL(
      String(get.mock.calls[0]?.[0]),
      'https://gateway.test'
    )
    expect(request.searchParams.get('request_id')).toBe('request-video-1')
  })
})
