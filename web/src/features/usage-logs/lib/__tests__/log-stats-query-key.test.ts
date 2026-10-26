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

For commercial licensing, please contact support@quantumnous.com
*/
import assert from 'node:assert/strict'

import { describe, test } from 'vitest'

import {
  buildCommonLogSearchKey,
  buildLogStatsQueryKey,
  buildMaterialLogFilterParams,
} from '../utils'

describe('usage log statistics query key', () => {
  test('keeps the statistics query stable when only pagination changes', () => {
    const filters = {
      type: ['2'],
      model: 'gpt-test',
      startTime: 1000,
      endTime: 2000,
    }

    const firstPage = buildLogStatsQueryKey({
      ...filters,
      page: 1,
      pageSize: 20,
    })
    const laterPage = buildLogStatsQueryKey({
      ...filters,
      page: 8,
      pageSize: 100,
    })

    assert.deepEqual(laterPage, firstPage)
  })

  test('changes the statistics query when a usage filter changes', () => {
    const initial = buildLogStatsQueryKey({ model: 'gpt-a' })
    const filtered = buildLogStatsQueryKey({ model: 'gpt-b' })

    assert.notDeepEqual(filtered, initial)
  })

  test('recognizes an unchanged filter even when pagination differs', () => {
    const current = buildCommonLogSearchKey({
      model: 'gpt-test',
      type: ['2'],
      page: 1,
    })
    const next = buildCommonLogSearchKey({
      model: 'gpt-test',
      type: ['2'],
      page: 9,
    })

    assert.equal(next, current)
  })
})

describe('material log QPM filters', () => {
  test('keeps username and other business filters while excluding dates and pagination', () => {
    const filters = buildMaterialLogFilterParams({
      username: 'alice',
      channel: '90',
      requestId: 'req-1',
      outcome: 'failure',
      startTime: 1,
      endTime: 2,
      page: 3,
    })

    assert.deepEqual(filters, {
      request_id: 'req-1',
      channel_id: '90',
      username: 'alice',
      outcome: 'failure',
    })
    assert.deepEqual(buildMaterialLogFilterParams({ username: 'bob' }), {
      username: 'bob',
    })
  })
})
