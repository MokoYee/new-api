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

import type { TFunction } from 'i18next'
import { describe, test } from 'vitest'

import { getManageAuditDetailsContent, renderAuditContent } from '../format'

const translate = ((key: string, options?: Record<string, unknown>) =>
  key.replaceAll(/{{(\w+)}}/g, (_, name: string) =>
    String(options?.[name] ?? '')
  )) as TFunction

describe('agent audit content', () => {
  test('renders managed-user creation and assignment from structured parameters', () => {
    const createContent = renderAuditContent(
      {
        op: {
          action: 'agent.user_create',
          params: { username: 'customer-a', target_user_id: 42 },
        },
      },
      translate
    )
    const assignContent = renderAuditContent(
      {
        op: {
          action: 'user.agent_assign',
          params: { target_user_id: 42, agent_id: 7 },
        },
      },
      translate
    )

    assert.equal(createContent, 'Created managed user customer-a (ID: 42)')
    assert.equal(
      assignContent,
      'Changed agent assignment for user ID 42 to agent ID 7'
    )
  })
})

describe('quota adjustment audit content', () => {
  test('keeps the user-visible note out of the operation text', () => {
    const content = renderAuditContent(
      {
        op: {
          action: 'user.quota_add',
          params: { quota: '$10', note: 'Customer-visible reason' },
        },
      },
      translate
    )

    assert.equal(content, 'Administrator increased quota by $10')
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

describe('audit detail content', () => {
  test('shows only the user-visible note for a structured quota adjustment', () => {
    const details = getManageAuditDetailsContent(
      3,
      'Administrator increased quota by $10; Note: Customer-visible reason',
      {
        op: {
          action: 'user.quota_add',
          params: { quota: '$10', note: '  Customer-visible reason  ' },
        },
      }
    )

    assert.equal(details, 'Customer-visible reason')
  })

  test('hides fallback content for a structured audit without a note', () => {
    const details = getManageAuditDetailsContent(
      3,
      'Administrator decreased quota by $5',
      {
        op: {
          action: 'user.quota_subtract',
          params: { quota: '$5', note: '   ' },
        },
      }
    )

    assert.equal(details, '')
  })

  test('hides fallback content for another recognized structured audit', () => {
    const details = getManageAuditDetailsContent(3, 'Updated user 123', {
      op: {
        action: 'user.update',
        params: { id: 123 },
      },
    })

    assert.equal(details, '')
  })

  test('keeps raw content for a legacy audit without a structured operation', () => {
    const details = getManageAuditDetailsContent(
      3,
      'Legacy audit details',
      null
    )

    assert.equal(details, 'Legacy audit details')
  })
})

describe('credential rotation audit content', () => {
  test('shows the API key ID without exposing credential values', () => {
    const content = renderAuditContent(
      {
        op: {
          action: 'user.ark_credential_rotate',
          params: { token_id: 42 },
        },
      },
      translate
    )

    assert.equal(content, 'Regenerated Ark AK/SK for API key 42')
  })
})

describe('application authorization audit content', () => {
  test('shows the authorized application from structured account security metadata', () => {
    const content = renderAuditContent(
      {
        op: {
          action: 'user.oauth_authorize',
          params: { client_id: 'sso_test', client_name: 'Test application' },
        },
      },
      translate
    )
    assert.equal(content, 'Authorized application Test application')
  })
})
