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

import {
  CHANNEL_FORM_DEFAULT_VALUES,
  channelFormSchema,
  transformFormDataToUpdatePayload,
} from '../channel-form'

function arkEditForm() {
  return {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'Ark Seedance',
    type: 10023,
    base_url: 'https://ark.cn-beijing.volces.com/api/v3',
    asset_base_url: 'https://ark.cn-beijing.volcengineapi.com',
    asset_region: 'cn-beijing',
    asset_project_name: 'project',
    models: 'doubao-seedance-2-0',
  }
}

function ecloudEditForm() {
  return {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'ECloudDance',
    type: 10022,
    base_url: 'https://video.example.com/api/v3',
    asset_base_url: 'https://asset.example.com',
    asset_pool_id: 'pool-main',
    models: 'doubao-seedance-2-0',
  }
}

describe('Ark Seedance credential edits', () => {
  test('sends only the material secret when the other credentials are blank', () => {
    const form = { ...arkEditForm(), material_secret_key: 'new-secret' }

    assert.equal(channelFormSchema.safeParse(form).success, true)
    const payload = transformFormDataToUpdatePayload(form, 312)
    assert.equal(payload.material_secret_key, 'new-secret')
    assert.equal('key' in payload, false)
    assert.equal('video_api_key' in payload, false)
    assert.equal('material_access_key' in payload, false)
  })

  test('omits all credentials when editing other settings', () => {
    const form = { ...arkEditForm(), remark: 'updated remark' }

    const payload = transformFormDataToUpdatePayload(form, 312)
    assert.equal(payload.remark, 'updated remark')
    assert.equal('key' in payload, false)
    assert.equal('video_api_key' in payload, false)
    assert.equal('material_access_key' in payload, false)
    assert.equal('material_secret_key' in payload, false)
  })

  test('sends video key and material access key as separate updates', () => {
    const form = {
      ...arkEditForm(),
      key: 'video-new',
      material_access_key: 'AK-new',
    }

    const payload = transformFormDataToUpdatePayload(form, 312)
    assert.equal(payload.video_api_key, 'video-new')
    assert.equal(payload.material_access_key, 'AK-new')
    assert.equal('material_secret_key' in payload, false)
    assert.equal('key' in payload, false)
  })
})

describe('ECloudDance credential edits', () => {
  test('allows updating one credential while the other fields stay blank', () => {
    const form = { ...ecloudEditForm(), material_secret_key: 'new-secret' }

    assert.equal(channelFormSchema.safeParse(form).success, true)
    const payload = transformFormDataToUpdatePayload(form, 10022)
    assert.equal(payload.material_secret_key, 'new-secret')
    assert.equal('key' in payload, false)
    assert.equal('video_api_key' in payload, false)
    assert.equal('material_access_key' in payload, false)
  })

  test('omits ECloudDance credentials when editing other settings', () => {
    const form = { ...ecloudEditForm(), remark: 'updated remark' }

    const payload = transformFormDataToUpdatePayload(form, 10022)
    assert.equal(payload.remark, 'updated remark')
    assert.equal('key' in payload, false)
    assert.equal('video_api_key' in payload, false)
    assert.equal('material_access_key' in payload, false)
    assert.equal('material_secret_key' in payload, false)
  })
})
