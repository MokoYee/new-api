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
import type { UsageStatsGroupBy, UsageStatsReportType } from '../types'

export interface UsageStatsReportConfig {
  reportType: UsageStatsReportType
  showModelFilter: boolean
  showPrimaryChannelFilter: boolean
  showAdvancedChannelFilter: boolean
  showUsernameFilter: boolean
  showUserRemarkFilter: boolean
  showTokenNameFilter: boolean
  showVolumeTotals: boolean
  includeModelParam: boolean
  includeChannelParam: boolean
  includeUsernameParam: boolean
  includeUserRemarkParam: boolean
  includeTokenNameParam: boolean
}

export function getUsageStatsReportConfig(
  reportType: UsageStatsReportType,
  canViewAll: boolean,
  groupBy: UsageStatsGroupBy,
  isManaged = false
): UsageStatsReportConfig {
  switch (reportType) {
    case 'channel':
      return {
        reportType,
        showModelFilter: true,
        showPrimaryChannelFilter: canViewAll,
        showAdvancedChannelFilter: false,
        showUsernameFilter: false,
        showUserRemarkFilter: false,
        showTokenNameFilter: false,
        showVolumeTotals: true,
        includeModelParam: true,
        includeChannelParam: canViewAll,
        includeUsernameParam: false,
        includeUserRemarkParam: false,
        includeTokenNameParam: false,
      }
    case 'user':
      return {
        reportType,
        showModelFilter: true,
        showPrimaryChannelFilter: canViewAll,
        showAdvancedChannelFilter: false,
        showUsernameFilter: canViewAll || isManaged,
        showUserRemarkFilter: canViewAll,
        showTokenNameFilter: true,
        showVolumeTotals: true,
        includeModelParam: true,
        includeChannelParam: canViewAll,
        includeUsernameParam: canViewAll || isManaged,
        includeUserRemarkParam: canViewAll,
        includeTokenNameParam: true,
      }
    case 'profit': {
      const isDetail = groupBy === 'detail'
      const isChannel = groupBy === 'channel'
      return {
        reportType,
        showModelFilter: canViewAll && (isDetail || isChannel),
        showPrimaryChannelFilter: canViewAll && (isDetail || isChannel),
        showAdvancedChannelFilter: false,
        showUsernameFilter: canViewAll && !isChannel,
        showUserRemarkFilter: canViewAll && !isChannel,
        showTokenNameFilter: false,
        showVolumeTotals: false,
        includeModelParam: canViewAll && (isDetail || isChannel),
        includeChannelParam: canViewAll && (isDetail || isChannel),
        includeUsernameParam: canViewAll && !isChannel,
        includeUserRemarkParam: canViewAll && !isChannel,
        includeTokenNameParam: false,
      }
    }
    default:
      return {
        reportType,
        showModelFilter: true,
        showPrimaryChannelFilter: false,
        showAdvancedChannelFilter: canViewAll,
        showUsernameFilter: canViewAll || isManaged,
        showUserRemarkFilter: false,
        showTokenNameFilter: false,
        showVolumeTotals: false,
        includeModelParam: true,
        includeChannelParam: canViewAll,
        includeUsernameParam: canViewAll || isManaged,
        includeUserRemarkParam: false,
        includeTokenNameParam: false,
      }
  }
}
