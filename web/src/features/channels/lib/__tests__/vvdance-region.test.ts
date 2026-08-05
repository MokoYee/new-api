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
import { describe, test } from 'bun:test'
import assert from 'node:assert/strict'

import {
  CHANNEL_FORM_DEFAULT_VALUES,
  buildSettingJSON,
  channelFormSchema,
} from '../channel-form'

function vvdanceForm(assetRegion: string) {
  return {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'VVDance overseas',
    type: 10021,
    base_url: 'https://vvdance.ai',
    key: 'api-key',
    api_secret: 'api-secret',
    models: 'dreamina-seedance-2-0-mini',
    asset_region: assetRegion,
  }
}

describe('VVDance material region', () => {
  test('persists a configured region in channel settings', () => {
    const form = vvdanceForm(' ap-southeast-1 ')

    assert.equal(channelFormSchema.safeParse(form).success, true)
    assert.equal(
      JSON.parse(buildSettingJSON(form)).asset_region,
      'ap-southeast-1'
    )
  })

  test('omits an empty region so the backend default remains authoritative', () => {
    const settings = JSON.parse(buildSettingJSON(vvdanceForm('  ')))

    assert.equal('asset_region' in settings, false)
  })

  test('rejects malformed configured regions', () => {
    const result = channelFormSchema.safeParse(vvdanceForm('AP Southeast 1'))

    assert.equal(result.success, false)
    if (!result.success) {
      assert.equal(
        result.error.issues.some((issue) => issue.path[0] === 'asset_region'),
        true
      )
    }
  })
})
