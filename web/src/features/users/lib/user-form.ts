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
import { z } from 'zod'

import {
  normalizeAdminPermissions,
  type AdminPermissionMatrix,
  type PermissionCatalog,
} from '@/lib/admin-permissions'
import { quotaUnitsToDollars } from '@/lib/format'
import { ROLE } from '@/lib/roles'

import { DEFAULT_GROUP } from '../constants'
import type { UserFormData, User } from '../types'

export const MAX_VIDEO_MATERIAL_RPM = 1_000_000
const VIDEO_MATERIAL_RPM_VALIDATION_MESSAGE =
  'Material upload RPM must be a whole number between 0 and 1,000,000.'

// ============================================================================
// Form Schema
// ============================================================================

export const userFormSchema = z.object({
  username: z.string().min(1, 'Username is required'),
  display_name: z.string().optional(),
  password: z.string().optional(),
  role: z.number().optional(),
  quota_dollars: z.number().min(0).optional(),
  group: z.string().optional(),
  remark: z.string().optional(),
  analytics_scope: z.boolean().optional(),
  model_square_access: z.boolean().optional(),
  api_billing_enabled: z.boolean().optional(),
  password_reset_required: z.boolean().optional(),
  video_material_disabled: z.boolean().optional(),
  video_material_rpm: z
    .number()
    .int(VIDEO_MATERIAL_RPM_VALIDATION_MESSAGE)
    .min(0, VIDEO_MATERIAL_RPM_VALIDATION_MESSAGE)
    .max(MAX_VIDEO_MATERIAL_RPM, VIDEO_MATERIAL_RPM_VALIDATION_MESSAGE)
    .optional(),
  admin_permissions: z
    .record(z.string(), z.record(z.string(), z.boolean()))
    .optional(),
})

export const agentManagedUserFormSchema = z.object({
  username: z.string().trim().min(1, 'Username is required').max(20),
  display_name: z.string().trim().max(20).optional(),
  password: z.string().min(8).max(20),
})

export type UserFormValues = z.infer<typeof userFormSchema>
export type AgentManagedUserFormValues = z.infer<
  typeof agentManagedUserFormSchema
>

// ============================================================================
// Form Defaults
// ============================================================================

export const USER_FORM_DEFAULT_VALUES: UserFormValues = {
  username: '',
  display_name: '',
  password: '',
  role: 1, // Default to common user
  quota_dollars: 0,
  group: DEFAULT_GROUP,
  remark: '',
  analytics_scope: false,
  model_square_access: false,
  api_billing_enabled: false,
  password_reset_required: true,
  video_material_rpm: 0,
  video_material_disabled: false,
  // Filled against the backend catalog at render time; see UsersMutateDrawer.
  admin_permissions: {},
}

export const AGENT_MANAGED_USER_FORM_DEFAULT_VALUES: AgentManagedUserFormValues =
  {
    username: '',
    display_name: '',
    password: '',
  }

// ============================================================================
// Form Data Transformation
// ============================================================================

/**
 * Transform form data to API payload
 */
export function transformFormDataToPayload(
  data: UserFormValues,
  userId?: number,
  catalog?: PermissionCatalog
): UserFormData & { id?: number } {
  const payload: UserFormData & { id?: number } = {
    username: data.username,
    display_name: data.display_name || data.username,
    password: data.password || undefined,
    password_reset_required: data.password_reset_required ?? false,
  }

  const role = userId === undefined ? data.role || 1 : (data.role ?? 0)

  // Only send the permission matrix when the target is an admin and the catalog
  // is available; without the catalog we cannot build a full matrix, so we omit
  // the field (the backend then leaves existing permissions untouched).
  if (role >= ROLE.ADMIN && catalog) {
    payload.admin_permissions = normalizeAdminPermissions(
      data.admin_permissions as AdminPermissionMatrix | undefined,
      catalog
    )
  }

  // For create: only send required fields
  if (userId === undefined) {
    payload.role = role
  } else {
    // For update: quota is adjusted atomically via /api/user/manage, not sent here
    payload.group = data.group
    payload.remark = data.remark || undefined
    payload.analytics_scope = data.analytics_scope ? 'all' : ''
    payload.model_square_access = data.model_square_access ?? false
    payload.api_billing_enabled = data.api_billing_enabled ?? false
    payload.video_material_rpm = data.video_material_rpm ?? 0
    payload.video_material_disabled = data.video_material_disabled ?? false
    payload.id = userId
  }

  return payload
}

/**
 * Transform user data to form defaults. The admin permission matrix is passed
 * through as-is (the backend already returns a full matrix); it is filled against
 * the catalog at render time in UsersMutateDrawer.
 */
export function transformUserToFormDefaults(user: User): UserFormValues {
  return {
    username: user.username,
    display_name: user.display_name,
    password: '',
    role: user.role,
    quota_dollars: quotaUnitsToDollars(user.quota),
    group: user.group || DEFAULT_GROUP,
    remark: user.remark || '',
    analytics_scope: user.analytics_scope === 'all',
    model_square_access: user.model_square_access ?? false,
    api_billing_enabled: user.api_billing_enabled ?? false,
    password_reset_required: user.password_reset_required ?? false,
    video_material_rpm: user.video_material_rpm ?? 0,
    video_material_disabled: user.video_material_disabled ?? false,
    admin_permissions: user.admin_permissions ?? {},
  }
}
