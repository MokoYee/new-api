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
/* eslint-disable react-refresh/only-export-components */
import { createContext, useContext, useState, type ReactNode } from 'react'

import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import type {
  ChannelAffinityInfo,
  LogsDataScope,
  UsageLogsViewMode,
} from '../types'

export type LogsViewScope = LogsDataScope
export type LogsViewAccess = 'self' | 'managed' | 'admin' | 'root'

export function resolveLogsViewAccess(role: number, scope: LogsViewScope): LogsViewAccess {
  if (scope === 'self') return 'self'
  if (role >= ROLE.SUPER_ADMIN) return 'root'
  if (role >= ROLE.ADMIN) return 'admin'
  return role === ROLE.AGENT ? 'managed' : 'self'
}

interface UsageLogsContextValue {
  viewMode: UsageLogsViewMode
  setViewMode: (mode: UsageLogsViewMode) => void
  selectedUserId: number | null
  setSelectedUserId: (userId: number | null) => void
  userInfoDialogOpen: boolean
  setUserInfoDialogOpen: (open: boolean) => void
  affinityTarget: ChannelAffinityInfo | null
  setAffinityTarget: (target: ChannelAffinityInfo | null) => void
  affinityDialogOpen: boolean
  setAffinityDialogOpen: (open: boolean) => void
  sensitiveVisible: boolean
  setSensitiveVisible: (visible: boolean) => void
  seedanceInternalDetailsVisible: boolean
  setSeedanceInternalDetailsVisible: (visible: boolean) => void
  viewScope: LogsViewScope
  setViewScope: (scope: LogsViewScope) => void
}

const UsageLogsContext = createContext<UsageLogsContextValue | undefined>(
  undefined
)

export function UsageLogsProvider({ children }: { children: ReactNode }) {
  const role = useAuthStore((state) => state.auth.user?.role)
  const [selectedUserId, setSelectedUserId] = useState<number | null>(null)
  const [userInfoDialogOpen, setUserInfoDialogOpen] = useState(false)
  const [affinityTarget, setAffinityTarget] =
    useState<ChannelAffinityInfo | null>(null)
  const [affinityDialogOpen, setAffinityDialogOpen] = useState(false)
  const [sensitiveVisible, setSensitiveVisible] = useState(true)
  const [seedanceInternalDetailsVisible, setSeedanceInternalDetailsVisible] =
    useState(true)
  const [viewScope, setViewScope] = useState<LogsViewScope>(() =>
    role === ROLE.AGENT ? 'managed' : 'all'
  )
  const [viewMode, setViewModeState] = useState<UsageLogsViewMode>(() => {
    if (typeof window === 'undefined') return 'common'
    return window.localStorage.getItem('usage_logs_view_mode') === 'seedance'
      ? 'seedance'
      : 'common'
  })
  const setViewMode = (mode: UsageLogsViewMode) => {
    setViewModeState(mode)
    if (typeof window !== 'undefined') {
      window.localStorage.setItem('usage_logs_view_mode', mode)
    }
  }

  return (
    <UsageLogsContext.Provider
      value={{
        viewMode,
        setViewMode,
        selectedUserId,
        setSelectedUserId,
        userInfoDialogOpen,
        setUserInfoDialogOpen,
        affinityTarget,
        setAffinityTarget,
        affinityDialogOpen,
        setAffinityDialogOpen,
        sensitiveVisible,
        setSensitiveVisible,
        seedanceInternalDetailsVisible,
        setSeedanceInternalDetailsVisible,
        viewScope,
        setViewScope,
      }}
    >
      {children}
    </UsageLogsContext.Provider>
  )
}

export function useUsageLogsContext() {
  const context = useContext(UsageLogsContext)
  if (!context) {
    throw new Error('useUsageLogsContext must be used within UsageLogsProvider')
  }
  return context
}

/**
 * 将角色和页面选择归一化为后端数据范围，并分别暴露跨用户字段与管理员字段权限。
 * Agent 的 managed 范围只能看到名下用户字段，不能复用管理员字段权限。
 */
export function useLogsViewScope() {
  const role = useAuthStore((state) => state.auth.user?.role ?? ROLE.GUEST)
  const { viewScope, setViewScope } = useUsageLogsContext()
  const isAdmin = role >= ROLE.ADMIN
  const isAgent = role === ROLE.AGENT
  let dataScope: LogsDataScope = 'self'
  if (isAdmin && viewScope !== 'self') {
    dataScope = 'all'
  } else if (isAgent && viewScope !== 'self') {
    dataScope = 'managed'
  }

  return {
    canManageScope: isAdmin || isAgent,
    isRootView: dataScope === 'all' && role === ROLE.SUPER_ADMIN,
    viewAccess: resolveLogsViewAccess(role, dataScope),
    isAdmin,
    isAgent,
    viewScope: dataScope,
    setViewScope,
    dataScope,
    showUserFields: dataScope !== 'self',
    showAdminFields: dataScope === 'all',
    isAdminView: dataScope === 'all',
  }
}
