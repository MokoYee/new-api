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

import { isVideoTaskAction, normalizeTaskAction } from '../mappers'

describe('task action compatibility', () => {
  test.each([
    ['generate', 'image_to_video'],
    ['textGenerate', 'text_to_video'],
    ['firstTailGenerate', 'first_tail_to_video'],
    ['referenceGenerate', 'reference_to_video'],
    ['remixGenerate', 'remix'],
    ['image_to_video', 'image_to_video'],
    ['text_to_video', 'text_to_video'],
  ])('normalizes %s to %s', (action, expected) => {
    assert.equal(normalizeTaskAction(action), expected)
    assert.equal(isVideoTaskAction(action), true)
  })

  test('does not classify unknown platform actions as video actions', () => {
    assert.equal(normalizeTaskAction('custom_action'), 'custom_action')
    assert.equal(isVideoTaskAction('custom_action'), false)
  })
})
