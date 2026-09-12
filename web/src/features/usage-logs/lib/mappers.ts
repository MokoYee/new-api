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
/**
 * Status mappers for different log types
 * Centralized mapper instances for consistent usage across components
 */
import {
  MJ_TASK_TYPE_MAPPINGS,
  MJ_STATUS_MAPPINGS,
  MJ_SUBMIT_RESULT_MAPPINGS,
  TASK_ACTIONS,
  TASK_ACTION_MAPPINGS,
  TASK_STATUS_MAPPINGS,
  TASK_PLATFORM_MAPPINGS,
} from '../constants'
import { createStatusMapper } from './status'

// ============================================================================
// MjProxy (Drawing) Logs Mappers
// ============================================================================

/**
 * MjProxy task type mapper
 */
export const mjTaskTypeMapper = createStatusMapper(MJ_TASK_TYPE_MAPPINGS)

/**
 * MjProxy task status mapper
 */
export const mjStatusMapper = createStatusMapper(MJ_STATUS_MAPPINGS)

/**
 * MjProxy submit result mapper
 */
export const mjSubmitResultMapper = createStatusMapper(
  MJ_SUBMIT_RESULT_MAPPINGS
)

// ============================================================================
// Task Logs Mappers
// ============================================================================

/**
 * Task action type mapper
 */
export const taskActionMapper = createStatusMapper(TASK_ACTION_MAPPINGS)

const TASK_ACTION_ALIASES: Record<string, string> = {
  [TASK_ACTIONS.GENERATE]: 'image_to_video',
  [TASK_ACTIONS.TEXT_GENERATE]: 'text_to_video',
  [TASK_ACTIONS.FIRST_TAIL_GENERATE]: 'first_tail_to_video',
  [TASK_ACTIONS.REFERENCE_GENERATE]: 'reference_to_video',
  [TASK_ACTIONS.REMIX_GENERATE]: 'remix',
}

/**
 * Normalize old persisted task actions to the official rc36 vocabulary.
 * Old records remain readable while new DTOs can use canonical action names.
 */
export function normalizeTaskAction(action: string): string {
  return TASK_ACTION_ALIASES[action] ?? action
}

export function isVideoTaskAction(action: string): boolean {
  return [
    'image_to_video',
    'text_to_video',
    'first_tail_to_video',
    'reference_to_video',
    'remix',
  ].includes(normalizeTaskAction(action))
}

/**
 * Task status mapper
 */
export const taskStatusMapper = createStatusMapper(TASK_STATUS_MAPPINGS)

/**
 * Task platform mapper
 */
export const taskPlatformMapper = createStatusMapper(TASK_PLATFORM_MAPPINGS)
