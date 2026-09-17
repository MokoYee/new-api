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
import { toIntlLocale } from '@/i18n/languages'

import type { ParsedTier, TimeTierCondition } from './billing-expr'

type Translate = (key: string) => string

export function timeTierLabel(
  tier: Pick<ParsedTier, 'label' | 'timeCondition'>,
  t: Translate
): string {
  if (tier.timeCondition && tier.label === 'peak') return t('Peak hours')
  if (tier.timeCondition && tier.label === 'off_peak') {
    return t('Off-peak hours')
  }
  return tier.label || t('Default')
}

function timeValue(
  condition: Extract<TimeTierCondition, { kind: 'time' }>,
  value: number,
  language: string
): string {
  if (condition.timeFunc === 'hour') {
    return `${String(value).padStart(2, '0')}:00`
  }
  return new Intl.DateTimeFormat(toIntlLocale(language), {
    weekday: 'long',
    timeZone: 'UTC',
  }).format(new Date(Date.UTC(2023, 0, 1 + value)))
}

export function timeTierConditionText(
  condition: TimeTierCondition | 'otherwise',
  t: Translate,
  language: string
): string {
  if (condition === 'otherwise') return t('Other times')
  if (condition.kind === 'time') {
    const op = {
      '<': '<',
      '<=': '≤',
      '>': '>',
      '>=': '≥',
      '==': '=',
      '!=': '≠',
    }[condition.op]
    return `${t(condition.timeFunc === 'hour' ? 'Hour' : 'Weekday')} ${op} ${timeValue(condition, condition.value, language)} (${condition.timezone})`
  }
  const { left, right } = condition
  // 只合并边界语义明确的范围；跨午夜的“或”保留为两个条件，避免误写成全天。
  if (
    condition.kind === 'and' &&
    left.kind === 'time' &&
    right.kind === 'time' &&
    left.timeFunc === right.timeFunc &&
    left.timezone === right.timezone &&
    left.op === '>=' &&
    ((left.timeFunc === 'hour' && right.op === '<') ||
      (left.timeFunc === 'weekday' && right.op === '<=')) &&
    left.value < right.value
  ) {
    return `${timeValue(left, left.value, language)}–${timeValue(right, right.value, language)} (${left.timezone})`
  }
  let leftText = timeTierConditionText(left, t, language)
  let rightText = timeTierConditionText(right, t, language)
  if (left.kind !== 'time' && left.kind !== condition.kind) {
    leftText = `(${leftText})`
  }
  if (right.kind !== 'time' && right.kind !== condition.kind) {
    rightText = `(${rightText})`
  }
  return `${leftText} ${t(condition.kind === 'and' ? 'and' : 'or')} ${rightText}`
}
