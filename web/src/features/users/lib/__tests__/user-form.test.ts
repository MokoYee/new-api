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
import { describe, expect, test } from 'vitest'

import {
  MAX_VIDEO_MATERIAL_RPM,
  transformFormDataToPayload,
  transformUserToFormDefaults,
  USER_FORM_DEFAULT_VALUES,
  userFormSchema,
} from '../user-form'

describe('user material upload rate limit form', () => {
  test('accepts zero and the configured maximum but rejects invalid boundaries', () => {
    for (const value of [0, MAX_VIDEO_MATERIAL_RPM]) {
      const result = userFormSchema.safeParse({
        ...USER_FORM_DEFAULT_VALUES,
        username: 'material-user',
        video_material_rpm: value,
      })
      expect(result.success).toBe(true)
    }

    for (const value of [-1, 1.5, MAX_VIDEO_MATERIAL_RPM + 1]) {
      const result = userFormSchema.safeParse({
        ...USER_FORM_DEFAULT_VALUES,
        username: 'material-user',
        video_material_rpm: value,
      })
      expect(result.success).toBe(false)
    }
  })

  test('sends the limit only for user updates', () => {
    const values = {
      ...USER_FORM_DEFAULT_VALUES,
      username: 'material-user',
      video_material_rpm: 30,
    }

    const createPayload = transformFormDataToPayload(values)
    const updatePayload = transformFormDataToPayload(values, 42)

    expect(createPayload.video_material_rpm).toBeUndefined()
    expect(createPayload.video_material_disabled).toBeUndefined()
    expect(updatePayload.video_material_rpm).toBe(30)
  })

  test('defaults users from an older backend response to unlimited', () => {
    const values = transformUserToFormDefaults({
      id: 42,
      username: 'legacy-user',
      display_name: 'Legacy User',
      quota: 0,
      used_quota: 0,
      request_count: 0,
      group: 'default',
      status: 1,
      role: 1,
    })

    expect(values.video_material_rpm).toBe(0)
    expect(values.video_material_disabled).toBe(false)
  })

  test.each([false, true])(
    'preserves material library restriction %s in updates',
    (disabled) => {
      const values = transformUserToFormDefaults({
        id: 42,
        username: 'material-user',
        display_name: 'Material User',
        quota: 0,
        used_quota: 0,
        request_count: 0,
        group: 'default',
        status: 1,
        role: 1,
        video_material_disabled: disabled,
      })
      expect(values.video_material_disabled).toBe(disabled)
      expect(
        transformFormDataToPayload(values, 42).video_material_disabled
      ).toBe(disabled)
    }
  )
})
