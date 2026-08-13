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
import { describe, expect, test } from 'bun:test'

import {
  getDurationStatusVariant,
  getVideoTaskDurationThresholds,
} from '../column-helpers'

describe('video task duration presentation', () => {
  test('keeps durations up to five minutes green', () => {
    expect(getDurationStatusVariant(300, 300, 900)).toBe('success')
  })

  test('shows durations over five and up to fifteen minutes in amber', () => {
    expect(getDurationStatusVariant(300.1, 300, 900)).toBe('warning')
    expect(getDurationStatusVariant(900, 300, 900)).toBe('warning')
  })

  test('uses muted red only after fifteen minutes', () => {
    expect(getDurationStatusVariant(900.1, 300, 900)).toBe('danger')
  })

  test('scales thresholds for thirty-second videos', () => {
    expect(getVideoTaskDurationThresholds(30)).toEqual({
      warningThresholdSec: 600,
      dangerThresholdSec: 1800,
    })
    expect(getDurationStatusVariant(600, 600, 1800)).toBe('success')
    expect(getDurationStatusVariant(600.1, 600, 1800)).toBe('warning')
    expect(getDurationStatusVariant(1800.1, 600, 1800)).toBe('danger')
  })

  test('keeps legacy thresholds for short, automatic, and unknown durations', () => {
    for (const duration of [15, 0, -1, undefined]) {
      expect(getVideoTaskDurationThresholds(duration)).toEqual({
        warningThresholdSec: 300,
        dangerThresholdSec: 900,
      })
    }
  })
})
