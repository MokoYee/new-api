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
import { createInstance } from 'i18next'
import { describe, expect, test } from 'vitest'

import en from '@/i18n/locales/en.json'
import zh from '@/i18n/locales/zh.json'

import type { AuditLog } from '../api'
import { buildAuditDetails } from '../lib/audit-details'

const cases = [
  {
    action: 'user.quota_add',
    params: {
      target_user_id: 42,
      target_username: 'quota-owner',
      requested_quota: 500000,
      quota: 500000,
      from: 500000,
      to: 1000000,
    },
    englishSummary: 'Increase quota $1',
    englishDescription: 'Balance: $1 → $2',
    chineseSummary: '增加额度 $1',
    chineseDescription: '余额：$1 → $2',
  },
  {
    action: 'user.quota_add',
    params: { quota: 500000 },
    englishSummary: 'Increase quota $1',
    englishDescription: 'Balance: Not recorded → Not recorded',
    chineseSummary: '增加额度 $1',
    chineseDescription: '余额：未记录 → 未记录',
  },
  {
    action: 'user.quota_subtract',
    params: { quota: 500000 },
    englishSummary: 'Decrease quota $1',
    englishDescription: 'Balance: Not recorded → Not recorded',
    chineseSummary: '减少额度 $1',
    chineseDescription: '余额：未记录 → 未记录',
  },
  {
    action: 'user.quota_override',
    params: { from: 500000, to: 0 },
    englishSummary: 'Set quota $0',
    englishDescription: 'Balance: $1 → $0',
    chineseSummary: '设置额度 $0',
    chineseDescription: '余额：$1 → $0',
  },
]

function quotaAuditEntry(
  action: string,
  params: Record<string, unknown>
): AuditLog {
  return {
    event_id: 'quota-event',
    user_id: 1,
    username: 'root',
    actor_role: 0,
    created_at: 1788600600,
    category: 'quota',
    action,
    token_ref: '',
    ip: '',
    user_agent: '',
    method: 'POST',
    route: '/api/user/manage',
    status: 200,
    success: true,
    request_id: 'quota-request',
    content: action,
    other: { op: { action, params } },
  }
}

describe('quota adjustment audit localization', () => {
  test.each(cases)('$action follows the active language', async (scenario) => {
    const i18n = createInstance()
    await i18n.init({
      lng: 'en',
      fallbackLng: 'en',
      resources: { en, zh },
      interpolation: { escapeValue: false },
    })
    const entry = quotaAuditEntry(scenario.action, scenario.params)

    const english = buildAuditDetails(entry, i18n.t)
    expect(english.operation?.summary).toBe(scenario.englishSummary)
    expect(english.operation?.description).toBe(scenario.englishDescription)
    expect(english.actor).toBe('')
    expect(english.actorRole).toBe('')

    await i18n.changeLanguage('zh')
    const chinese = buildAuditDetails(entry, i18n.t)
    expect(chinese.operation?.summary).toBe(scenario.chineseSummary)
    expect(chinese.operation?.description).toBe(scenario.chineseDescription)
  })

  test('shows the recorded exchange rate snapshot without changing quota amounts', async () => {
    const i18n = createInstance()
    await i18n.init({
      lng: 'en',
      fallbackLng: 'en',
      resources: { en, zh },
      interpolation: { escapeValue: false },
    })
    const entry = quotaAuditEntry('user.quota_add', {
      quota: 500000,
      from: 500000,
      to: 1000000,
      exchange_rate_snapshot: {
        amount: '1',
        currency: 'USD',
        exchange_rate: '6.75',
        rate_source: 'manual',
      },
    })

    const english = buildAuditDetails(entry, i18n.t)
    expect(english.operation?.fields).toContainEqual({
      label: 'Exchange rate snapshot',
      value: '6.75 · Input',
    })
    expect(english.operation?.summary).toBe('Increase quota $1')

    await i18n.changeLanguage('zh')
    const chinese = buildAuditDetails(entry, i18n.t)
    expect(chinese.operation?.fields).toContainEqual({
      label: '汇率快照',
      value: '6.75 · 输入',
    })
    expect(chinese.operation?.summary).toBe('增加额度 $1')

    const systemEntry = quotaAuditEntry('user.quota_add', {
      quota: 500000,
      exchange_rate_snapshot: {
        exchange_rate: '6.8',
        rate_source: 'system_setting',
      },
    })
    const systemDetail = buildAuditDetails(systemEntry, i18n.t)
    expect(systemDetail.operation?.fields).toContainEqual({
      label: '汇率快照',
      value: '6.8 · 默认',
    })
  })

  test('preserves legacy formatted quota values without inventing balances', async () => {
    const i18n = createInstance()
    await i18n.init({ lng: 'en', resources: { en } })
    const detail = buildAuditDetails(
      quotaAuditEntry('user.quota_add', {
        quota: 'legacy formatted quota',
      }),
      i18n.t
    )

    expect(detail.operation?.summary).toBe(
      'Increase quota legacy formatted quota'
    )
    expect(detail.operation?.description).toBe(
      'Balance: Not recorded → Not recorded'
    )
  })
})
