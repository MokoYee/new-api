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
import { describe, test } from 'node:test'

import {
  advanceFrontendUpdateCandidate,
  type FrontendUpdateCandidate,
} from '../frontend-update-state'

describe('frontend update candidate confirmation', () => {
  test('confirms only after the same revision is observed three times', () => {
    let candidate: FrontendUpdateCandidate | null = null

    const first = advanceFrontendUpdateCandidate(candidate, 'revision-b', 3)
    candidate = first.candidate
    assert.equal(first.confirmed, false)

    const second = advanceFrontendUpdateCandidate(candidate, 'revision-b', 3)
    candidate = second.candidate
    assert.equal(second.confirmed, false)

    const third = advanceFrontendUpdateCandidate(candidate, 'revision-b', 3)
    assert.equal(third.confirmed, true)
    assert.equal(third.candidate.confirmations, 3)
  })

  test('restarts confirmation when rolling nodes return another revision', () => {
    const first = advanceFrontendUpdateCandidate(null, 'revision-b', 3)
    const second = advanceFrontendUpdateCandidate(
      first.candidate,
      'revision-c',
      3
    )

    assert.equal(second.confirmed, false)
    assert.deepEqual(second.candidate, {
      signature: 'revision-c',
      confirmations: 1,
    })
  })
})
