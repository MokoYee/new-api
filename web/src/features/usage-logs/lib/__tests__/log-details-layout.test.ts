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

import { getLogDetailsWidthClass } from '../log-details-layout'

const seedreamExpression =
  'tier("seedream_5_pro", fixed(max(in_img - 1, 0) * 0.02 + (out_img - out_img_large) * 0.3 + out_img_large * 0.6))'
const perSecondVideoExpression =
  'param("resolution") == "720p" ? tier("720p", fixed(param("duration") * 0.6)) : tier("1080p", fixed(param("duration") * 1))'

describe('log details dialog width', () => {
  test('keeps regular and unstructured billing details compact', () => {
    assert.equal(getLogDetailsWidthClass(false, ''), 'sm:max-w-lg')
    assert.equal(
      getLogDetailsWidthClass(true, 'unsupported(expression)'),
      'sm:max-w-lg'
    )
  })

  test('uses a medium dialog for fixed image and video pricing matrices', () => {
    assert.equal(
      getLogDetailsWidthClass(true, seedreamExpression),
      'sm:max-w-2xl'
    )
    assert.equal(
      getLogDetailsWidthClass(true, perSecondVideoExpression),
      'sm:max-w-2xl'
    )
  })

  test('reserves the wide dialog for tiered price tables', () => {
    assert.equal(
      getLogDetailsWidthClass(
        true,
        'len <= 200000 ? tier("standard", p * 3 + c * 15) : tier("long", p * 6 + c * 22.5)'
      ),
      'sm:max-w-4xl lg:max-w-5xl'
    )
  })

  test('keeps an output-only video tier table at a medium width', () => {
    assert.equal(
      getLogDetailsWidthClass(
        true,
        'param("resolution") == "4k" ? tier("4k_video", c * 2.353) : param("resolution") == "1080p" ? tier("1080p", c * 7.5) : tier("480p_720p", c * 6.765)'
      ),
      'sm:max-w-2xl'
    )
  })
})
