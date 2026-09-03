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

function bytePlusForm(videoCDNBaseURL: string) {
  return {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'Ark Seedance',
    type: 10023,
    base_url: 'https://ark.ap-southeast.bytepluses.com/api/v3',
    asset_base_url: 'https://ark.ap-southeast-1.byteplusapi.com',
    asset_region: 'ap-southeast-1',
    asset_project_name: 'production',
    key: 'video-api-key',
    material_access_key: 'material-access-key',
    material_secret_key: 'material-secret-key',
    models: 'dreamina-seedance-2-0',
    video_cdn_base_url: videoCDNBaseURL,
  }
}

describe('Ark Seedance video CDN base URL', () => {
  test('uses the default unified material region when it is empty', () => {
    const form = bytePlusForm('')
    form.asset_region = ''

    assert.equal(channelFormSchema.safeParse(form).success, true)
    assert.equal(
      JSON.parse(buildSettingJSON(form)).asset_region,
      'ap-southeast-1'
    )
  })

  test('persists a validated HTTPS origin in channel settings', () => {
    const form = bytePlusForm(' https://cdn.example.com/ ')

    assert.equal(channelFormSchema.safeParse(form).success, true)
    assert.equal(
      JSON.parse(buildSettingJSON(form)).video_cdn_base_url,
      'https://cdn.example.com'
    )
  })

  test('rejects a CDN URL containing a path', () => {
    const result = channelFormSchema.safeParse(
      bytePlusForm('https://cdn.example.com/video')
    )

    assert.equal(result.success, false)
    if (!result.success) {
      assert.equal(
        result.error.issues.some(
          (issue) => issue.path[0] === 'video_cdn_base_url'
        ),
        true
      )
    }
  })
})
