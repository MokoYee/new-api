/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option)
any later version.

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

import type { Channel } from '../../types'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  transformFormDataToCreatePayload,
  transformChannelToFormDefaults,
} from '../channel-form'

function channelForm(type: number, disabled: boolean) {
  return {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    type,
    disable_data_inspection: disabled,
  }
}

describe('Ali content inspection setting', () => {
  test('defaults to disabled and persists explicit enablement for Ali only', () => {
    const disabledSettings = JSON.parse(
      transformFormDataToCreatePayload(channelForm(17, false)).channel
        .settings || '{}'
    )
    const enabledSettings = JSON.parse(
      transformFormDataToCreatePayload(channelForm(17, true)).channel
        .settings || '{}'
    )

    assert.equal(disabledSettings.disable_data_inspection, false)
    assert.equal(enabledSettings.disable_data_inspection, true)
  })

  test('removes the Ali-only setting when changing to another channel type', () => {
    const form = channelForm(1, true)
    form.settings = '{"disable_data_inspection":true}'

    const settings = JSON.parse(
      transformFormDataToCreatePayload(form).channel.settings || '{}'
    )

    assert.equal('disable_data_inspection' in settings, false)
  })

  test('loads the persisted setting when editing an Ali channel', () => {
    const channel = {
      name: 'Ali Wan',
      type: 17,
      status: 1,
      settings: '{"disable_data_inspection":true}',
      channel_info: {
        is_multi_key: false,
        multi_key_size: 0,
        multi_key_polling_index: 0,
        multi_key_mode: 'random',
      },
    } as Channel

    assert.equal(
      transformChannelToFormDefaults(channel).disable_data_inspection,
      true
    )
  })
})
