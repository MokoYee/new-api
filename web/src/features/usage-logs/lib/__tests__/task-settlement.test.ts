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
import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import { getTaskBillingEvent, getTaskSettlementSummary } from '../format'

describe('getTaskSettlementSummary', () => {
  test('returns a positive delta for an additional task charge', () => {
    assert.deepEqual(
      getTaskSettlementSummary(
        { type: 2, quota: 4_279 },
        {
          pre_consumed_quota: 14_000,
          actual_quota: 18_279,
        }
      ),
      {
        preConsumedQuota: 14_000,
        actualQuota: 18_279,
        deltaQuota: 4_279,
      }
    )
  })

  test('returns a negative delta for a task refund', () => {
    assert.deepEqual(
      getTaskSettlementSummary(
        { type: 6, quota: 4_000 },
        {
          pre_consumed_quota: 18_000,
          actual_quota: 14_000,
        }
      ),
      {
        preConsumedQuota: 18_000,
        actualQuota: 14_000,
        deltaQuota: -4_000,
      }
    )
  })

  test('derives a terminal failure settlement from a historical task refund', () => {
    assert.deepEqual(
      getTaskSettlementSummary(
        { type: 6, quota: 18_000 },
        { task_id: 'task-failed', reason: 'upstream failed' }
      ),
      {
        preConsumedQuota: 18_000,
        actualQuota: 0,
        deltaQuota: -18_000,
      }
    )
  })

  test('rejects incomplete or invalid settlement metadata', () => {
    assert.equal(
      getTaskSettlementSummary(
        { type: 2, quota: 18_000 },
        { pre_consumed_quota: 18_000 }
      ),
      null
    )
    assert.equal(
      getTaskSettlementSummary(
        { type: 6, quota: 1 },
        {
          task_id: 'task-invalid',
          pre_consumed_quota: -1,
          actual_quota: 0,
        }
      ),
      null
    )
  })
})

describe('getTaskBillingEvent', () => {
  test('labels a task submission without settlement metadata as pre-consumed', () => {
    assert.equal(
      getTaskBillingEvent(
        { type: 2, quota: 14_000 },
        { is_task: true, task_id: 'task-1' }
      ),
      'pre_consumed'
    )
  })

  test('labels a higher actual task cost as an additional charge', () => {
    assert.equal(
      getTaskBillingEvent(
        { type: 2, quota: 4_000 },
        {
          task_id: 'task-1',
          pre_consumed_quota: 14_000,
          actual_quota: 18_000,
        }
      ),
      'additional_charge'
    )
  })

  test('labels a lower actual task cost as a refunded difference', () => {
    assert.equal(
      getTaskBillingEvent(
        { type: 6, quota: 4_000 },
        {
          task_id: 'task-1',
          pre_consumed_quota: 18_000,
          actual_quota: 14_000,
        }
      ),
      'refunded_difference'
    )
  })

  test('keeps a failed full task refund as an async task refund', () => {
    assert.equal(
      getTaskBillingEvent(
        { type: 6, quota: 18_000 },
        { task_id: 'task-failed', reason: 'upstream failed' }
      ),
      'failure_refund'
    )
  })

  test('does not relabel ordinary consume or refund logs', () => {
    assert.equal(getTaskBillingEvent({ type: 2, quota: 1 }, null), null)
    assert.equal(getTaskBillingEvent({ type: 6, quota: 1 }, null), null)
  })
})
