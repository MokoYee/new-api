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

import { describe, expect, test } from 'vitest'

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

const SEEDANCE_BEARER_CHANNEL_TYPE = SEEDANCE_CHANNEL_TYPES.seedanceBearer

function seedanceBearerForm() {
  return {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'Seedance',
    type: SEEDANCE_BEARER_CHANNEL_TYPE,
    base_url: 'https://video.example.com/api/v3',
    key: 'sk-seedance-test',
    models: 'doubao-seedance-2-5-260628',
    asset_project_name: 'default',
  }
}

describe('Seedance channel', () => {
  test('configures Lumlum video tasks without material settings', () => {
    const type = SEEDANCE_CHANNEL_TYPES.lumlum
    expect(CHANNEL_TYPE_OPTIONS).toContainEqual({
      value: type,
      label: 'Lumlum Seedance',
    })
    const form = {
      ...seedanceBearerForm(),
      type,
      base_url: 'https://video.example.com/api/open-platform/v1',
      asset_base_url: 'http://unused.example.com',
      asset_region: 'unused_region',
      asset_project_name: 'unused\nproject',
    }
    expect(channelFormSchema.safeParse(form).success).toBe(true)
    const setting = JSON.parse(buildSettingJSON(form))
    expect(setting).not.toHaveProperty('asset_base_url')
    expect(setting).not.toHaveProperty('asset_region')
    expect(setting).not.toHaveProperty('asset_project_name')
    for (const invalid of [
      { ...form, base_url: '' },
      { ...form, base_url: 'http://video.example.com' },
      { ...form, key: 'one|two' },
      { ...form, multi_key_mode: 'batch' },
    ]) {
      expect(channelFormSchema.safeParse(invalid).success).toBe(false)
    }
  })

  test('configures MLSLabs with a full service URL and model mapping', () => {
    const type = SEEDANCE_CHANNEL_TYPES.mlsvnex
    expect(CHANNEL_TYPE_OPTIONS).toContainEqual({
      value: type,
      label: 'MLSLabs Seedance',
    })
    const form = {
      ...seedanceBearerForm(),
      type,
      base_url: 'https://video.example.com/ai/api/seedance2FromBot:1.1',
      model_mapping: '{"doubao-seedance-2-0":"seedance2FromBot"}',
      asset_base_url: '',
    }
    expect(channelFormSchema.safeParse(form).success).toBe(true)
    const setting = JSON.parse(buildSettingJSON(form))
    expect(setting).not.toHaveProperty('asset_base_url')
    expect(setting).not.toHaveProperty('asset_region')
    expect(setting).not.toHaveProperty('asset_project_name')
    expect(
      channelFormSchema.safeParse({
        ...form,
        asset_base_url: 'http://unused.example.com',
        asset_region: 'unused_region',
        asset_project_name: 'unused\nproject',
      }).success
    ).toBe(true)
    expect(getDefaultBaseUrl(type)).toBe('')
    for (const invalid of [
      { ...form, base_url: '' },
      { ...form, key: 'one|two' },
      { ...form, multi_key_mode: 'batch' },
      { ...form, base_url: 'http://video.example.com' },
    ]) {
      expect(channelFormSchema.safeParse(invalid).success).toBe(false)
    }
  })

  test('registers independent channel metadata and defaults', () => {
    assert.deepEqual(
      CHANNEL_TYPE_OPTIONS.find(
        (item) => item.value === SEEDANCE_BEARER_CHANNEL_TYPE
      ),
      { value: SEEDANCE_BEARER_CHANNEL_TYPE, label: 'Seedance' }
    )
    assert.equal(getDefaultBaseUrl(SEEDANCE_BEARER_CHANNEL_TYPE), '')
    assert.equal(getChannelTypeIcon(SEEDANCE_BEARER_CHANNEL_TYPE), 'Doubao')
    assert.equal(
      getKeyPromptForType(SEEDANCE_BEARER_CHANNEL_TYPE),
      'Enter API key for this channel'
    )
  })

  test('uses the default material ProjectName when the hidden field is empty', () => {
    const form = { ...seedanceBearerForm(), asset_project_name: '' }

    assert.equal(channelFormSchema.safeParse(form).success, true)
    assert.equal(
      JSON.parse(buildSettingJSON(form)).asset_project_name,
      'default'
    )
  })

  test('uses the default unified material region when it is empty', () => {
    const form = { ...seedanceBearerForm(), asset_region: '' }

    assert.equal(channelFormSchema.safeParse(form).success, true)
    assert.equal(JSON.parse(buildSettingJSON(form)).asset_region, 'cn-beijing')
  })

  test('persists the normalized material ProjectName', () => {
    const form = { ...seedanceBearerForm(), asset_project_name: ' production ' }

    assert.equal(channelFormSchema.safeParse(form).success, true)
    assert.equal(
      JSON.parse(buildSettingJSON(form)).asset_project_name,
      'production'
    )
  })

  test('persists an optional material base URL', () => {
    const shared = seedanceBearerForm()
    assert.equal(JSON.parse(buildSettingJSON(shared)).asset_base_url, '')

    const dedicated = {
      ...seedanceBearerForm(),
      asset_base_url: ' https://material.example.com/assets/ ',
    }
    assert.equal(channelFormSchema.safeParse(dedicated).success, true)
    assert.equal(
      JSON.parse(buildSettingJSON(dedicated)).asset_base_url,
      'https://material.example.com/assets'
    )
  })

  test('restores the default ProjectName for existing channels without one', () => {
    const channel = {
      name: 'Seedance',
      type: SEEDANCE_BEARER_CHANNEL_TYPE,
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
      { ...seedanceBearerForm(), multi_key_mode: 'batch' as const },
      { ...seedanceBearerForm(), key: 'sk-one|sk-two' },
      { ...seedanceBearerForm(), base_url: 'http://video.example.com/api/v3' },
      {
        ...seedanceBearerForm(),
        asset_base_url: 'http://material.example.com',
      },
      { ...seedanceBearerForm(), asset_project_name: 'project\nother' },
    ]

    for (const form of invalidForms) {
      assert.equal(channelFormSchema.safeParse(form).success, false)
    }
  })

  test('configures DX Seedance independently with the same Bearer form contract', () => {
    const dxType = SEEDANCE_CHANNEL_TYPES.dxSeedance
    assert.deepEqual(
      CHANNEL_TYPE_OPTIONS.find((item) => item.value === dxType),
      {
        value: dxType,
        label: 'DX Seedance',
      }
    )
    assert.equal(getDefaultBaseUrl(dxType), '')

    const form = {
      ...seedanceBearerForm(),
      name: 'DX Seedance',
      type: dxType,
      base_url: 'https://video.example.com',
      asset_base_url: 'https://material.example.com',
    }
    assert.equal(channelFormSchema.safeParse(form).success, true)
    const settings = JSON.parse(buildSettingJSON(form))
    assert.equal(settings.asset_base_url, 'https://material.example.com')
    assert.equal(settings.asset_project_name, 'default')
    assert.equal(settings.asset_region, 'cn-beijing')

    const channel = {
      name: 'DX Seedance',
      type: dxType,
      status: 1,
      models: form.models,
      group: 'default',
      channel_info: {},
      setting: '{}',
    } as Channel
    assert.equal(
      transformChannelToFormDefaults(channel).asset_project_name,
      'default'
    )
    assert.equal(
      channelFormSchema.safeParse({ ...form, multi_key_mode: 'batch' }).success,
      false
    )
  })

  test('configures Sophnet with isolated material settings and single credentials', () => {
    const sophnetType = SEEDANCE_CHANNEL_TYPES.sophnet
    assert.deepEqual(
      CHANNEL_TYPE_OPTIONS.find((item) => item.value === sophnetType),
      { value: sophnetType, label: 'Sophnet Seedance' }
    )
    const form = {
      ...seedanceBearerForm(),
      name: 'Sophnet Seedance',
      type: sophnetType,
      models: 'sophvideo-2.0',
      base_url: 'https://video.example.com',
      asset_base_url: 'https://material.example.com',
    }
    assert.equal(channelFormSchema.safeParse(form).success, true)
    const settings = JSON.parse(buildSettingJSON(form))
    assert.equal(settings.asset_base_url, form.asset_base_url)
    assert.equal(settings.asset_project_name, 'default')
    assert.equal(settings.asset_region, 'cn-beijing')
    for (const invalid of [
      { ...form, multi_key_mode: 'batch' },
      { ...form, key: 'one|two' },
      { ...form, base_url: 'http://video.example.com' },
      { ...form, asset_base_url: 'http://material.example.com' },
      { ...form, asset_project_name: 'project\nother' },
    ]) {
      assert.equal(channelFormSchema.safeParse(invalid).success, false)
    }
  })
})
