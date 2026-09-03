import { describe, test } from 'bun:test'
import assert from 'node:assert/strict'

import {
  CHANNEL_FORM_DEFAULT_VALUES,
  channelFormSchema,
  transformFormDataToCreatePayload,
} from '../channel-form'

function channelForm(statusCodeMapping: string) {
  return {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'status mapping test',
    type: 1,
    key: 'test-key',
    models: 'test-model',
    status_code_mapping: statusCodeMapping,
  }
}

describe('status code mapping', () => {
  test('rejects legacy scalar mappings', () => {
    assert.equal(
      channelFormSchema.safeParse(channelForm('{"429": 503}')).success,
      false
    )
  })

  test('requires a custom message when upstream error passthrough is disabled', () => {
    const result = channelFormSchema.safeParse(
      channelForm('{"429":{"code":429,"passthrough_body":false}}')
    )
    assert.equal(result.success, false)
  })

  test('preserves advanced message behavior in the channel payload', () => {
    const payload = transformFormDataToCreatePayload(
      channelForm(
        '{"429":{"code":429,"keywords":["token-plan"],"passthrough_body":false,"custom_message":"quota exhausted"}}'
      )
    )
    assert.equal(
      payload.channel.status_code_mapping,
      JSON.stringify(
        {
          '429': {
            code: '429',
            keywords: ['token-plan'],
            passthrough_body: false,
            custom_message: 'quota exhausted',
          },
        },
        null,
        2
      )
    )
  })
})
