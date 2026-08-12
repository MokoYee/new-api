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
import { describe, test } from 'node:test'

import { getCachePricingUsage } from '../format'

describe('cache pricing usage', () => {
  test('enables cache-read pricing for a non-Claude read-only cache hit', () => {
    const usage = getCachePricingUsage({
      cache_tokens: 88,
      cache_creation_tokens: 0,
      claude: false,
    })

    assert.deepEqual(usage, {
      read: true,
      creation: false,
      creation5m: false,
      creation1h: false,
    })
  })

  test('uses split cache-creation pricing without duplicating aggregate pricing', () => {
    const usage = getCachePricingUsage({
      cache_tokens: 100,
      cache_creation_tokens: 300,
      cache_creation_tokens_5m: 200,
      cache_creation_tokens_1h: 100,
      claude: true,
    })

    assert.deepEqual(usage, {
      read: true,
      creation: false,
      creation5m: true,
      creation1h: true,
    })
  })

  test('keeps aggregate pricing when cache-creation tokens have an unsplit remainder', () => {
    const usage = getCachePricingUsage({
      cache_creation_tokens: 350,
      cache_creation_tokens_5m: 200,
      cache_creation_tokens_1h: 100,
    })

    assert.deepEqual(usage, {
      read: false,
      creation: true,
      creation5m: true,
      creation1h: true,
    })
  })
})
