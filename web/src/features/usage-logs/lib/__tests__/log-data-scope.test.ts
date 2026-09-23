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
import { describe, test } from 'vitest'

import { buildApiParams, buildBaseParams } from '../utils'

const privilegedSearch = {
  username: 'alice',
  userId: 42,
  channel: '17',
  requestId: 'req-public',
  upstreamRequestId: 'req-upstream',
}

describe('usage log data scopes', () => {
  test('managed scope keeps user filters and drops upstream internals', () => {
    const params = buildApiParams({
      page: 1,
      pageSize: 20,
      searchParams: privilegedSearch,
      dataScope: 'managed',
    })

    assert.equal(params.username, 'alice')
    assert.equal(params.user_id, 42)
    assert.equal(params.request_id, 'req-public')
    assert.equal(params.channel, undefined)
    assert.equal(params.upstream_request_id, undefined)
  })

  test('self scope ignores every cross-user filter', () => {
    const params = buildApiParams({
      page: 1,
      pageSize: 20,
      searchParams: privilegedSearch,
      dataScope: 'self',
    })

    assert.equal(params.username, undefined)
    assert.equal(params.user_id, undefined)
    assert.equal(params.channel, undefined)
    assert.equal(params.upstream_request_id, undefined)
  })

  test('task base parameters include channel only for the admin scope', () => {
    const managed = buildBaseParams({
      page: 1,
      pageSize: 20,
      searchParams: privilegedSearch,
    })
    const admin = buildBaseParams({
      page: 1,
      pageSize: 20,
      searchParams: privilegedSearch,
      includeChannel: true,
    })

    assert.equal(managed.channel_id, undefined)
    assert.equal(admin.channel_id, '17')
  })
})
