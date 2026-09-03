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

import { SEEDANCE_CHANNEL_TYPES } from '../../components/drawers/provider-extensions/seedance-channel-config'
import { CHANNEL_TYPE_OPTIONS } from '../../constants'
import type { Channel } from '../../types'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  buildSettingJSON,
  channelFormSchema,
  transformChannelToFormDefaults,
} from '../channel-form'
import { getDefaultBaseUrl } from '../channel-type-config'
import { getChannelTypeIcon, getKeyPromptForType } from '../channel-utils'

const K23_CHANNEL_TYPE = SEEDANCE_CHANNEL_TYPES.k23Seedance

function k23Form() {
  return {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'K23 Seedance',
    type: K23_CHANNEL_TYPE,
    base_url: 'https://ai.k23.cn/seedance',
    key: 'sk-k23',
    models: 'doubao-seedance-2-5-260628',
    asset_project_name: 'default',
  }
}

describe('K23 Seedance channel', () => {
  test('registers independent channel metadata and defaults', () => {
    assert.deepEqual(
      CHANNEL_TYPE_OPTIONS.find((item) => item.value === K23_CHANNEL_TYPE),
      { value: K23_CHANNEL_TYPE, label: 'K23 Seedance' }
    )
    assert.equal(
      getDefaultBaseUrl(K23_CHANNEL_TYPE),
      'https://ai.k23.cn/seedance'
    )
    assert.equal(getChannelTypeIcon(K23_CHANNEL_TYPE), 'Doubao')
    assert.equal(getKeyPromptForType(K23_CHANNEL_TYPE), 'Enter the K23 API key')
  })

  test('uses the default material ProjectName when the hidden field is empty', () => {
    const form = { ...k23Form(), asset_project_name: '' }

    assert.equal(channelFormSchema.safeParse(form).success, true)
    assert.equal(
      JSON.parse(buildSettingJSON(form)).asset_project_name,
      'default'
    )
  })

  test('uses the default unified material region when it is empty', () => {
    const form = { ...k23Form(), asset_region: '' }

    assert.equal(channelFormSchema.safeParse(form).success, true)
    assert.equal(JSON.parse(buildSettingJSON(form)).asset_region, 'cn-beijing')
  })

  test('persists the normalized material ProjectName', () => {
    const form = { ...k23Form(), asset_project_name: ' production ' }

    assert.equal(channelFormSchema.safeParse(form).success, true)
    assert.equal(
      JSON.parse(buildSettingJSON(form)).asset_project_name,
      'production'
    )
  })

  test('restores the default ProjectName for existing channels without one', () => {
    const channel = {
      name: 'K23 Seedance',
      type: K23_CHANNEL_TYPE,
      status: 1,
      models: 'doubao-seedance-2-5-260628',
      group: 'default',
      channel_info: {},
      setting: '{}',
    } as Channel

    assert.equal(
      transformChannelToFormDefaults(channel).asset_project_name,
      'default'
    )
  })

  test('rejects multi-key credentials, insecure URLs, and invalid projects', () => {
    const invalidForms = [
      { ...k23Form(), multi_key_mode: 'batch' as const },
      { ...k23Form(), key: 'sk-one|sk-two' },
      { ...k23Form(), base_url: 'http://ai.k23.cn/seedance' },
      { ...k23Form(), asset_project_name: 'project\nother' },
    ]

    for (const form of invalidForms) {
      assert.equal(channelFormSchema.safeParse(form).success, false)
    }
  })
})
