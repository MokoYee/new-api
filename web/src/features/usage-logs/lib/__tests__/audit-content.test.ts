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

For commercial licensing, please contact support@quantumnous.com
*/
import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import type { TFunction } from 'i18next'

import { renderAuditContent } from '../format'

const translate = ((key: string, options?: Record<string, unknown>) =>
  key.replaceAll(/{{(\w+)}}/g, (_, name: string) =>
    String(options?.[name] ?? '')
  )) as TFunction

describe('quota adjustment audit content', () => {
  test('appends the user-visible note to a quota adjustment', () => {
    const content = renderAuditContent(
      {
        op: {
          action: 'user.quota_add',
          params: { quota: '$10', note: 'Customer-visible reason' },
        },
      },
      translate
    )

    assert.equal(
      content,
      'Administrator increased quota by $10 · Note: Customer-visible reason'
    )
  })

  test('keeps the default operation description when the note is empty', () => {
    const content = renderAuditContent(
      {
        op: {
          action: 'user.quota_subtract',
          params: { quota: '$5', note: '   ' },
        },
      },
      translate
    )

    assert.equal(content, 'Administrator decreased quota by $5')
  })
})
