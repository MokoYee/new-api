import { describe, expect, test } from 'vitest'

import { CHANNEL_TYPE_TASK_PLUGIN } from '../../constants'
import { channelSchema } from '../../types'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  buildSettingJSON,
  channelFormSchema,
  transformChannelToFormDefaults,
} from '../channel-form'

const validForm = {
  ...CHANNEL_FORM_DEFAULT_VALUES,
  name: 'Upstream gateway',
  models: 'test-model',
  group: ['default'],
}

describe('upstream request ID response header', () => {
  test('saves a configured header and restores it when editing the channel', () => {
    const form = {
      ...validForm,
      upstream_request_id_header: ' X-Client-Request-ID ',
    }
    const parsed = channelFormSchema.parse(form)
    const setting = buildSettingJSON(parsed)
    const channel = channelSchema.parse({
      id: 1,
      type: 59,
      key: '',
      name: form.name,
      status: 1,
      created_time: 0,
      test_time: 0,
      response_time: 0,
      balance_updated_time: 0,
      models: form.models,
      setting,
    })

    expect(JSON.parse(setting).upstream_request_id_header).toBe(
      'X-Client-Request-ID'
    )
    expect(
      transformChannelToFormDefaults(channel).upstream_request_id_header
    ).toBe('X-Client-Request-ID')
  })

  test.each(['', '   '])(
    'accepts an empty header %j for the default behavior',
    (header) => {
      const parsed = channelFormSchema.parse({
        ...validForm,
        upstream_request_id_header: header,
      })

      expect(
        JSON.parse(buildSettingJSON(parsed)).upstream_request_id_header
      ).toBe('')
    }
  )

  test.each([
    'X Request ID',
    'X-Request-ID\r\nInjected: value',
    'x'.repeat(65),
  ])('rejects invalid header %j on the header field', (header) => {
    const result = channelFormSchema.safeParse({
      ...validForm,
      upstream_request_id_header: header,
    })

    expect(result.success).toBe(false)
    if (!result.success) {
      expect(result.error.issues[0]?.path).toEqual([
        'upstream_request_id_header',
      ])
    }
  })
})

describe('AIHub channel setting', () => {
  test('saves and restores the AIHub upstream route', () => {
    const form = {
      ...validForm,
      type: CHANNEL_TYPE_TASK_PLUGIN,
      base_url: 'https://aihubrouter.com',
      task_plugin_key: 'aihub',
      aihub_channel: 'h3-cn' as const,
    }
    const parsed = channelFormSchema.parse(form)
    const setting = buildSettingJSON(parsed)
    const channel = channelSchema.parse({
      id: 2,
      type: form.type,
      key: '',
      name: form.name,
      status: 1,
      created_time: 0,
      test_time: 0,
      response_time: 0,
      balance_updated_time: 0,
      models: form.models,
      setting,
    })

    expect(JSON.parse(setting).aihub_channel).toBe('h3-cn')
    expect(transformChannelToFormDefaults(channel).aihub_channel).toBe('h3-cn')
  })

  test('rejects an unsupported AIHub route', () => {
    const result = channelFormSchema.safeParse({
      ...validForm,
      type: CHANNEL_TYPE_TASK_PLUGIN,
      base_url: 'https://aihubrouter.com',
      task_plugin_key: 'aihub',
      aihub_channel: 'invalid',
    })

    expect(result.success).toBe(false)
  })
})
