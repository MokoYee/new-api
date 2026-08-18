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
import { describe, expect, test } from 'bun:test'

import type { TaskLog } from '../../../types'
import { resolveTaskVideoPreviewURL } from '../task-logs-columns'

function taskLog(overrides: Partial<TaskLog>): TaskLog {
  return {
    id: 1,
    user_id: 1,
    platform: 'wan',
    task_id: 'task_wan',
    action: 'textGenerate',
    channel_id: 17,
    quota: 0,
    submit_time: 1,
    status: 'SUCCESS',
    ...overrides,
  }
}

describe('task video preview URL', () => {
  test('uses a successful Wan task result URL', () => {
    const resultURL = 'https://example.com/wan-video.mp4'

    expect(resolveTaskVideoPreviewURL(taskLog({ result_url: resultURL }))).toBe(
      resultURL
    )
  })

  test('keeps the legacy video proxy fallback', () => {
    expect(
      resolveTaskVideoPreviewURL(
        taskLog({ task_id: 'task_legacy', fail_reason: 'https://legacy.test' })
      )
    ).toBe('/v1/videos/task_legacy/content')
  })

  test('rejects unsafe result URL schemes', () => {
    expect(
      resolveTaskVideoPreviewURL(taskLog({ result_url: 'javascript:alert(1)' }))
    ).toBeUndefined()
  })

  test('does not broaden direct result links to unrelated task platforms', () => {
    expect(
      resolveTaskVideoPreviewURL(
        taskLog({
          platform: 'suno',
          result_url: 'https://example.com/not-a-video.mp4',
        })
      )
    ).toBeUndefined()
  })
})
