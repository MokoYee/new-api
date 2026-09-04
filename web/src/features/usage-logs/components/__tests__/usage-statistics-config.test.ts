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

import { getUsageStatsReportConfig } from '../../lib/usage-stats-report-config'

describe('usage statistics report filters', () => {
  test('exposes username filtering for channel usage', () => {
    const config = getUsageStatsReportConfig('channel', true)

    assert.equal(config.showUsernameFilter, true)
    assert.equal(config.includeUsernameParam, true)
  })

  test('exposes channel filtering for every administrator user usage grouping', () => {
    const config = getUsageStatsReportConfig('user', true)

    assert.equal(config.showPrimaryChannelFilter, true)
    assert.equal(config.includeChannelParam, true)
  })

  test('keeps channel filtering unavailable to self-scoped user reports', () => {
    const config = getUsageStatsReportConfig('user', false)

    assert.equal(config.showPrimaryChannelFilter, false)
    assert.equal(config.includeChannelParam, false)
  })

  test('does not change summary report channel filter behavior', () => {
    const config = getUsageStatsReportConfig('summary', true)

    assert.equal(config.showPrimaryChannelFilter, false)
    assert.equal(config.showAdvancedChannelFilter, true)
    assert.equal(config.includeChannelParam, true)
  })

  test('exposes only username filtering for managed user reports', () => {
    const config = getUsageStatsReportConfig('user', false, true)

    assert.equal(config.showUsernameFilter, true)
    assert.equal(config.includeUsernameParam, true)
    assert.equal(config.showPrimaryChannelFilter, false)
    assert.equal(config.includeChannelParam, false)
    assert.equal(config.showUserRemarkFilter, false)
  })
})
