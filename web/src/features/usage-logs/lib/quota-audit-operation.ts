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
import { formatLogQuota } from '@/lib/format'

type Translate = (key: string, opts?: Record<string, unknown>) => string

const QUOTA_OPERATIONS: Record<string, { label: string }> = {
  'user.quota_add': { label: 'Increase quota' },
  'user.quota_subtract': { label: 'Decrease quota' },
  'user.quota_override': { label: 'Set quota' },
}

function quotaText(value: unknown, t: Translate): string {
  if (typeof value === 'number' && Number.isFinite(value)) {
    return formatLogQuota(value)
  }
  if (typeof value === 'string' && value.trim()) return value
  return t('Not recorded')
}

function exchangeRateSnapshotText(
  value: unknown,
  t: Translate
): string | null {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) {
    return null
  }
  const snapshot = value as Record<string, unknown>
  const rate = snapshot.exchange_rate
  if (
    (typeof rate !== 'string' || !rate.trim()) &&
    (typeof rate !== 'number' || !Number.isFinite(rate))
  ) {
    return null
  }
  const source =
    snapshot.rate_source === 'manual' ? t('Manual input') : t('System default')
  const amount = snapshot.amount
  const currency = snapshot.currency
  const amountText =
    (typeof amount === 'string' || typeof amount === 'number') &&
    (typeof currency === 'string' || typeof currency === 'number')
      ? `${String(amount)} ${String(currency)} · `
      : ''
  return `${amountText}${String(rate)} · ${source}`
}

export function buildQuotaAuditOperation(
  action: string,
  params: Record<string, unknown>,
  success: boolean,
  t: Translate
) {
  const unknownMode = action === 'generic' && params.action === 'add_quota'
  const operation = unknownMode
    ? { label: 'Adjust quota' }
    : QUOTA_OPERATIONS[action]
  if (!operation) return null
  const name =
    typeof params.target_username === 'string'
      ? params.target_username.trim()
      : ''
  let id = ''
  if (
    typeof params.target_user_id === 'number' &&
    Number.isFinite(params.target_user_id)
  ) {
    id = String(params.target_user_id)
  } else if (typeof params.target_user_id === 'string') {
    id = params.target_user_id.trim()
  }
  let requested = params.requested_quota ?? params.quota
  if (requested === undefined && success && action === 'user.quota_override') {
    requested = params.to
  }
  const amount = quotaText(requested, t)
  const hasAmount =
    (typeof requested === 'number' && Number.isFinite(requested)) ||
    (typeof requested === 'string' && requested.trim() !== '')
  const headline = t(operation.label)
  const identifier = hasAmount ? amount : ''
  const summary = identifier ? `${headline} ${identifier}` : headline
  let description = ''
  const fields: { label: string; value: string; copyable?: boolean }[] = [
    { label: t('Target username'), value: name || t('Not recorded') },
    { label: t('User ID'), value: id || t('Not recorded'), copyable: !!id },
    {
      label: t('Adjustment mode'),
      value: unknownMode
        ? String(params.mode || t('Not recorded'))
        : t(operation.label),
    },
  ]
  const exchangeRateSnapshot = exchangeRateSnapshotText(
    params.exchange_rate_snapshot,
    t
  )
  if (exchangeRateSnapshot) {
    fields.push({
      label: t('Exchange rate snapshot'),
      value: exchangeRateSnapshot,
    })
  }
  fields.push({ label: t('Requested quota'), value: amount })
  if (success) {
    const before = quotaText(params.from, t)
    const after = quotaText(params.to, t)
    const unchanged =
      params.from !== undefined &&
      params.from !== null &&
      params.from !== '' &&
      params.from === params.to &&
      (typeof params.from === 'string' || typeof params.from === 'number')
    let change = `${before} → ${after}`
    if (unchanged) change = `${t('Quota unchanged')} · ${change}`
    description = t('Balance: {{change}}', { change })
    fields.push(
      { label: t('Quota before adjustment'), value: before },
      { label: t('Quota after adjustment'), value: after }
    )
  } else {
    const reasons: Record<string, string> = {
      invalid_parameters: t('Invalid adjustment parameters'),
      permission_denied: t('Insufficient permission to adjust this user'),
      target_not_found: t('Target user not found'),
      quota_limit_exceeded: t('Wallet quota limit exceeded'),
      database_error: t('Quota update failed'),
    }
    const reason =
      typeof params.failure_reason === 'string'
        ? reasons[params.failure_reason]
        : undefined
    if (reason) description = `${t('Failure reason')}: ${reason}`
    fields.push({
      label: t('Failure reason'),
      value: reason || t('Not recorded'),
    })
  }
  return { headline, summary, identifier, description, fields }
}
