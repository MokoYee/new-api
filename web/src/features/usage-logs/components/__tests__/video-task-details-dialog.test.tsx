/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.
*/
import { render, screen, cleanup } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeAll, expect, test } from 'vitest'

import en from '@/i18n/locales/en.json'

import type { SeedanceTaskLog } from '../../types'
import { VideoTaskDetailsDialog } from '../dialogs/video-task-details-dialog'
import { UsageLogsProvider } from '../usage-logs-provider'

const i18n = createInstance()

const taskLog: SeedanceTaskLog = {
  id: 1,
  user_id: 1,
  group: 'default',
  token_id: 1,
  token_name: 'video-token',
  request_id: 'request-1',
  submit_time: 100,
  finish_time: 200,
  task_id: 'task-1',
  upstream_task_id: 'upstream-task-1',
  status: 'SUCCESS',
  model: 'doubao-seedance-2-0',
  resolution: '720p',
  duration: 5,
  model_price: 46,
  group_ratio: 0.8,
  pre_consumed_quota: 4600000,
  actual_quota: 2000000,
  quota_delta: -2600000,
  total_tokens: 108900,
  completion_tokens: 108900,
  input_has_video: true,
  result_url: 'https://example.com/result.mp4',
}

beforeAll(async () => {
  await i18n.init({
    lng: 'en',
    resources: { en },
    interpolation: { escapeValue: false },
  })
})

afterEach(() => {
  cleanup()
})

function renderDialog(log: SeedanceTaskLog = taskLog) {
  return render(
    <I18nextProvider i18n={i18n}>
      <UsageLogsProvider>
        <VideoTaskDetailsDialog log={log} open onOpenChange={() => undefined} />
      </UsageLogsProvider>
    </I18nextProvider>
  )
}

test('keeps repeated task fields out of the details dialog', () => {
  renderDialog()

  expect(screen.queryByText('Upstream Task ID')).toBeNull()
  expect(screen.queryByText('View the complete details for this task')).toBeNull()
  expect(screen.queryByText('task-1')).toBeNull()
  expect(screen.queryByText('Model')).toBeNull()
  expect(screen.queryByText('Resolution')).toBeNull()
  expect(screen.queryByText('Submit Time')).toBeNull()
  expect(screen.queryByText('Finish Time')).toBeNull()
  expect(screen.getAllByText('Request ID')).toHaveLength(1)
  expect(screen.getByText('108,900')).toBeTruthy()
  expect(screen.queryByText('video-token')).toBeNull()
  expect(screen.queryByText('default')).toBeNull()
  expect(screen.queryByText('108.9K')).toBeNull()
  expect(screen.queryByText('Completion Tokens')).toBeNull()
  expect(screen.getByText('Model Price')).toBeTruthy()
  expect(screen.getByText('Reserved')).toBeTruthy()
  expect(screen.getByText('Billing Details')).toBeTruthy()
  const settlement = screen.getByText(/Settlement Refund:/)
  expect(settlement.textContent).toMatch(/-/)
  expect(settlement).toHaveClass('text-emerald-600')
  expect(screen.getByText('Video Link')).toBeTruthy()
})

test('renders a positive settlement adjustment with a plus sign and amber color', () => {
  renderDialog({ ...taskLog, quota_delta: 1500000 })

  const settlement = screen.getByText(/Settlement Surcharge:/)
  expect(settlement.textContent).toMatch(/\+/)
  expect(settlement).toHaveClass('text-amber-600')
})

test('shows only the failure reason when a video task fails', () => {
  renderDialog({
    ...taskLog,
    status: 'FAILURE',
    result_url: 'https://example.com/failed.mp4',
    fail_reason: 'Video generation failed.',
  })

  expect(screen.getByText('Fail Reason')).toBeTruthy()
  expect(screen.getByText('Video generation failed.')).toBeTruthy()
  expect(screen.queryByText('108,900')).toBeNull()
  expect(screen.getByText('Billing Details')).toBeTruthy()
  expect(screen.queryByText('Result')).toBeNull()
  expect(screen.queryByText('Video Link')).toBeNull()
  expect(screen.queryByText('https://example.com/failed.mp4')).toBeNull()
})
