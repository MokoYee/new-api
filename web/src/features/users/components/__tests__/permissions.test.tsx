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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import type { User } from '../../types'
import { UsersMutateDrawer } from '../users-mutate-drawer'
import { UsersProvider } from '../users-provider'

const target: User = {
  id: 2,
  username: 'managed-admin',
  display_name: 'Managed admin',
  role: 10,
  status: 1,
  quota: 0,
  used_quota: 0,
  request_count: 0,
  group: 'default',
}
const label = "View other accounts' audit logs"
const description =
  'View audit records from user and admin roles. Root records are always excluded.'

function renderPermissions(
  viewerRole: number,
  allowed?: boolean,
  editedUser: User = target
) {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'operator', role: viewerRole })
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/authz/catalog') {
      return {
        data: {
          success: true,
          data: {
            resources: [
              {
                resource: 'audit',
                label_key: 'Audit Logs',
                actions: [
                  {
                    action: 'read',
                    label_key: label,
                    description_key: description,
                  },
                ],
              },
            ],
            roles: [{ key: 'admin', grants: { audit: { read: false } } }],
          },
        },
      }
    }
    if (url === '/api/group/') {
      return { data: { success: true, data: ['default'] } }
    }
    if (url === '/api/verify/methods') {
      return {
        data: {
          success: true,
          data: {
            scope: 'admin.user.update',
            methods: [{ method: '2fa', available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    return {
      data: {
        success: true,
        data: {
          ...editedUser,
          admin_permissions:
            allowed === undefined ? {} : { audit: { read: allowed } },
        },
      },
    }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <UsersProvider>
        <UsersMutateDrawer
          open
          onOpenChange={() => undefined}
          currentRow={editedUser}
        />
      </UsersProvider>
    </QueryClientProvider>
  )
  return get
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})

it.each([1, 10])(
  'groups material upload RPM below the disable switch and preserves saving for role %s',
  async (role) => {
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    renderPermissions(100, undefined, {
      ...target,
      role,
      video_material_disabled: true,
      video_material_rpm: 12,
    })
    await screen.findByDisplayValue('Managed admin')

    const section = screen
      .getByRole('heading', { name: 'Material Library' })
      .closest('section')
    if (!section) throw new Error('Material library section is missing')
    const materialControls = within(section)
    const toggle = materialControls.getByRole('switch', {
      name: 'Disable material library',
    })
    const rpm = materialControls.getByRole('spinbutton', {
      name: 'Material upload RPM',
    })
    expect(rpm).toHaveValue(12)
    expect(
      toggle.compareDocumentPosition(rpm) & Node.DOCUMENT_POSITION_FOLLOWING
    ).not.toBe(0)
    await userEvent.clear(rpm)
    await userEvent.type(rpm, '25')
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/user/',
        expect.objectContaining({ id: 2, video_material_rpm: 25 })
      )
    )
    expect(put.mock.calls[0][1]).not.toHaveProperty('video_material_disabled')
  }
)

it.each([undefined, true])(
  'saves the independent material library restriction (previous=%s)',
  async (disabled) => {
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    renderPermissions(10, undefined, {
      ...target,
      role: 1,
      video_material_disabled: disabled,
    })
    await screen.findByDisplayValue('Managed admin')
    expect(
      screen.getByRole('heading', { name: 'Material Library' })
    ).toBeVisible()
    const toggle = screen.getByRole('switch', {
      name: 'Disable material library',
    })
    await waitFor(() =>
      expect(toggle).toHaveAttribute('aria-checked', String(!!disabled))
    )
    await userEvent.click(toggle)
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/user/',
        expect.objectContaining({
          id: 2,
          video_material_disabled: !disabled,
        })
      )
    )
  }
)

it.each([false, true])(
  'editing user details leaves an unchanged material restriction untouched (disabled=%s)',
  async (disabled) => {
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    renderPermissions(10, undefined, {
      ...target,
      role: 1,
      video_material_disabled: disabled,
    })
    const displayName = await screen.findByDisplayValue('Managed admin')
    await userEvent.clear(displayName)
    await userEvent.type(displayName, 'Updated user')
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/user/',
        expect.objectContaining({
          id: 2,
          display_name: 'Updated user',
        })
      )
    )
    expect(put.mock.calls[0][1]).not.toHaveProperty('video_material_disabled')
  }
)

it.each([undefined, true])(
  'root can save an audit grant or revocation after step-up verification (previous=%s)',
  async (allowed) => {
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: {
          proof_token: 'update-proof',
          method: '2fa',
          scope: 'admin.user.update',
          expires_at: Math.floor(Date.now() / 1000) + 60,
        },
      },
    })
    renderPermissions(100, allowed)
    await screen.findByDisplayValue('Managed admin')
    const toggle = await screen.findByRole('button', { name: label })
    await waitFor(() =>
      expect(toggle).toHaveAttribute('aria-pressed', String(!!allowed))
    )
    expect(toggle).toHaveAccessibleDescription(description)
    await userEvent.click(toggle)
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    // The permission matrix changed, so the save waits for verification.
    expect(put).not.toHaveBeenCalled()
    await userEvent.type(
      await screen.findByLabelText('Authenticator code or backup code'),
      '123456'
    )
    await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/user/',
        expect.objectContaining({
          id: 2,
          admin_permissions: { audit: { read: !allowed } },
        }),
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'update-proof' },
          singleUseAuthorization: true,
        })
      )
    )
  }
)

it('root saving an administrator without changing permissions or password does not verify', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const get = renderPermissions(100, true)
  const displayName = await screen.findByDisplayValue('Managed admin')
  await userEvent.clear(displayName)
  await userEvent.type(displayName, 'Renamed admin')
  await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/user/',
      expect.objectContaining({ id: 2, display_name: 'Renamed admin' }),
      {}
    )
  )
  expect(put.mock.calls[0][1]).not.toHaveProperty('admin_permissions')
  expect(get).not.toHaveBeenCalledWith('/api/verify/methods', expect.anything())
})

it('admin cannot edit the audit permission even when the catalog is available', async () => {
  renderPermissions(10)
  await screen.findByDisplayValue('Managed admin')
  expect(screen.queryByRole('button', { name: label })).not.toBeInTheDocument()
})

it.each(['', 'all'])(
  'saves extended usage permission without changing the user role (previous=%s)',
  async (scope) => {
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    renderPermissions(10, undefined, {
      ...target,
      role: 1,
      analytics_scope: scope,
    })
    await screen.findByDisplayValue('Managed admin')
    expect(
      screen.getByRole('heading', { name: 'Extended Permissions' })
    ).toBeVisible()
    expect(screen.getByText('Usage Statistics')).toBeVisible()
    const checkbox = screen.getByRole('checkbox', {
      name: "View all users' usage statistics",
    })
    await waitFor(() =>
      expect(checkbox).toHaveAttribute('aria-checked', String(scope === 'all'))
    )
    await userEvent.click(checkbox)
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/user/',
        expect.objectContaining({
          id: 2,
          analytics_scope: scope === 'all' ? '' : 'all',
        })
      )
    )
    expect(put.mock.calls[0][1]).not.toHaveProperty('admin_permissions')
  }
)

it.each([false, true])(
  'saves model square access without changing the user role (previous=%s)',
  async (allowed) => {
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    renderPermissions(10, undefined, {
      ...target,
      role: 1,
      model_square_access: allowed,
    })
    await screen.findByDisplayValue('Managed admin')
    expect(screen.getByText('Model Square')).toBeVisible()
    const checkbox = screen.getByRole('checkbox', {
      name: 'Access the model square',
    })
    await waitFor(() =>
      expect(checkbox).toHaveAttribute('aria-checked', String(allowed))
    )
    await userEvent.click(checkbox)
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/user/',
        expect.objectContaining({
          id: 2,
          model_square_access: !allowed,
        })
      )
    )
    expect(put.mock.calls[0][1]).not.toHaveProperty('admin_permissions')
  }
)

// 计费授权归入扩展权限，同时保留超管编辑管理员的授权与撤销。
it.each([
  { viewerRole: 10, targetRole: 1, enabled: undefined },
  { viewerRole: 10, targetRole: 1, enabled: true },
  { viewerRole: 100, targetRole: 10, enabled: undefined },
  { viewerRole: 100, targetRole: 10, enabled: true },
])(
  'groups API billing under extended permissions and saves it for role $targetRole (previous=$enabled)',
  async ({ viewerRole, targetRole, enabled }) => {
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    renderPermissions(viewerRole, undefined, {
      ...target,
      role: targetRole,
      api_billing_enabled: enabled,
    })
    await screen.findByDisplayValue('Managed admin')
    const toggle = screen.getByRole('checkbox', {
      name: 'Authorize API billing information',
    })
    await waitFor(() =>
      expect(toggle).toHaveAttribute('aria-checked', String(!!enabled))
    )
    const section = screen
      .getByRole('heading', { name: 'Extended Permissions' })
      .closest('section')
    if (!section) throw new Error('Extended permissions section is missing')
    expect(section).toContainElement(toggle)
    expect(
      within(section)
        .getAllByRole('heading', { level: 4 })
        .map((heading) => heading.textContent)
    ).toEqual(
      targetRole === 1
        ? ['Usage Statistics', 'Model Square', 'API Billing Information']
        : ['API Billing Information']
    )
    await userEvent.click(toggle)
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/user/',
        expect.objectContaining({ id: 2, api_billing_enabled: !enabled })
      )
    )
    expect(put.mock.calls[0][1]).not.toHaveProperty('role')
  }
)
