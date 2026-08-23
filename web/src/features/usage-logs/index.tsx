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
import { getRouteApi, useNavigate } from '@tanstack/react-router'
import { useCallback, useMemo, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout'
import type { NavGroup } from '@/components/layout/types'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { CacheStatsDialog } from '@/features/system-settings/general/channel-affinity/cache-stats-dialog'
import { useSidebarConfig } from '@/hooks/use-sidebar-config'

import { UserInfoDialog } from './components/dialogs/user-info-dialog'
import {
  type LogsViewScope,
  UsageLogsProvider,
  useLogsViewScope,
  useUsageLogsContext,
} from './components/usage-logs-provider'
import { UsageLogsTable } from './components/usage-logs-table'
import { UsageStatisticsTable } from './components/usage-statistics-table'
import { UsageStatisticsWatermark } from './components/usage-statistics-watermark'
import { getDefaultSeedanceTimeRange, getDefaultTimeRange } from './lib/utils'
import {
  isUsageLogsSectionId,
  USAGE_LOGS_DEFAULT_SECTION,
  type UsageLogsSectionId,
} from './section-registry'
import type { LogCategory } from './types'

const route = getRouteApi('/_authenticated/usage-logs/$section')
const TASK_LOG_SECTIONS = ['drawing', 'task'] as const
const ADMIN_TASK_LOG_SECTIONS = ['drawing', 'task', 'material'] as const

const SECTION_META: Record<UsageLogsSectionId, { titleKey: string }> = {
  common: {
    titleKey: 'Common Logs',
  },
  drawing: {
    titleKey: 'Drawing Logs',
  },
  task: {
    titleKey: 'Task Logs',
  },
  material: {
    titleKey: 'Material Logs',
  },
  statistics: {
    titleKey: 'Usage Statistics',
  },
}

function UsageLogsContent() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const searchParams = route.useSearch()
  const params = route.useParams()
  const activeCategory: UsageLogsSectionId =
    params.section && isUsageLogsSectionId(params.section)
      ? params.section
      : USAGE_LOGS_DEFAULT_SECTION
  const {
    viewMode,
    setViewMode,
    selectedUserId,
    userInfoDialogOpen,
    setUserInfoDialogOpen,
    affinityTarget,
    affinityDialogOpen,
    setAffinityDialogOpen,
  } = useUsageLogsContext()
  const { canManageScope, isAdmin, isAgent, viewScope, setViewScope } =
    useLogsViewScope()
  const tabNavGroups = useMemo<NavGroup[]>(() => {
    const sections = isAdmin ? ADMIN_TASK_LOG_SECTIONS : TASK_LOG_SECTIONS
    return [
      {
        title: 'Task Logs',
        items: sections.map((section) => ({
          title: SECTION_META[section].titleKey,
          url: `/usage-logs/${section}`,
        })),
      },
    ]
  }, [isAdmin])
  const filteredTabGroups = useSidebarConfig(tabNavGroups)
  const visibleSections = useMemo(
    () =>
      (filteredTabGroups[0]?.items ?? [])
        .map((item) => {
          if (!('url' in item) || typeof item.url !== 'string') return null
          return item.url.split('/').pop() ?? null
        })
        .filter((section): section is UsageLogsSectionId =>
          Boolean(section && isUsageLogsSectionId(section))
        ),
    [filteredTabGroups]
  )

  const handleSectionChange = useCallback(
    (section: string) => {
      void navigate({
        to: '/usage-logs/$section',
        params: { section: section as UsageLogsSectionId },
      })
    },
    [navigate]
  )

  const handleViewScopeChange = useCallback(
    (scope: string) => {
      if (scope === 'all' || scope === 'managed' || scope === 'self') {
        setViewScope(scope as LogsViewScope)
      }
    },
    [setViewScope]
  )

  const handleViewModeChange = useCallback(
    (seedance: boolean) => {
      const nextMode = seedance ? 'seedance' : 'common'
      const range = seedance
        ? getDefaultSeedanceTimeRange()
        : getDefaultTimeRange()
      void navigate({
        to: '/usage-logs/$section',
        params: { section: activeCategory },
        search: {
          page: 1,
          pageSize: searchParams.pageSize,
          startTime: range.start.getTime(),
          endTime: range.end.getTime(),
        },
      }).then(() => setViewMode(nextMode))
    },
    [activeCategory, navigate, searchParams.pageSize, setViewMode]
  )

  let pageMeta = SECTION_META.task
  if (
    viewMode === 'seedance' &&
    activeCategory !== 'statistics' &&
    activeCategory !== 'material'
  ) {
    pageMeta = { titleKey: 'Seedance Logs' }
  } else if (activeCategory === 'common' || activeCategory === 'statistics') {
    pageMeta = SECTION_META[activeCategory]
  }
  const showTaskSwitcher =
    viewMode !== 'seedance' &&
    activeCategory !== 'common' &&
    activeCategory !== 'statistics' &&
    visibleSections.length > 1
  const viewModeSwitch = activeCategory !== 'statistics' &&
    activeCategory !== 'material' && (
      <div className='flex items-center gap-2 text-xs font-medium'>
        <span
          className={
            viewMode === 'common' ? 'text-foreground' : 'text-muted-foreground'
          }
        >
          {t('Common')}
        </span>
        <Switch
          checked={viewMode === 'seedance'}
          onCheckedChange={handleViewModeChange}
          aria-label={t('Switch log view')}
        />
        <span
          className={
            viewMode === 'seedance'
              ? 'text-foreground'
              : 'text-muted-foreground'
          }
        >
          Seedance
        </span>
      </div>
    )
  let content: ReactNode
  if (
    viewMode === 'seedance' &&
    activeCategory !== 'statistics' &&
    activeCategory !== 'material'
  ) {
    content = <UsageLogsTable logCategory='seedance' />
  } else if (activeCategory === 'statistics') {
    content = (
      <UsageStatisticsWatermark>
        <UsageStatisticsTable />
      </UsageStatisticsWatermark>
    )
  } else {
    content = <UsageLogsTable logCategory={activeCategory as LogCategory} />
  }

  return (
    <>
      <SectionPageLayout fixedContent>
        <SectionPageLayout.Title>
          {t(pageMeta.titleKey)}
        </SectionPageLayout.Title>
        {(viewModeSwitch ||
          (canManageScope &&
            activeCategory !== 'statistics' &&
            activeCategory !== 'material')) && (
          <SectionPageLayout.Actions>
            {viewModeSwitch}
            {canManageScope && (
              <Tabs value={viewScope} onValueChange={handleViewScopeChange}>
                <TabsList>
                  <TabsTrigger value={isAgent ? 'managed' : 'all'}>
                    {t('All')}
                  </TabsTrigger>
                  <TabsTrigger value='self'>{t('Only Mine')}</TabsTrigger>
                </TabsList>
              </Tabs>
            )}
          </SectionPageLayout.Actions>
        )}
        <SectionPageLayout.Content>
          <div className='flex h-full min-h-0 flex-col gap-4'>
            {showTaskSwitcher && (
              <Tabs value={activeCategory} onValueChange={handleSectionChange}>
                <TabsList className='max-w-full flex-wrap justify-start group-data-horizontal/tabs:h-auto'>
                  {visibleSections.map((section) => (
                    <TabsTrigger key={section} value={section}>
                      {t(SECTION_META[section].titleKey)}
                    </TabsTrigger>
                  ))}
                </TabsList>
              </Tabs>
            )}
            <div className='min-h-0 flex-1'>{content}</div>
          </div>
        </SectionPageLayout.Content>
      </SectionPageLayout>

      {isAdmin && (
        <>
          <UserInfoDialog
            userId={selectedUserId}
            open={userInfoDialogOpen}
            onOpenChange={setUserInfoDialogOpen}
          />

          <CacheStatsDialog
            open={affinityDialogOpen}
            onOpenChange={setAffinityDialogOpen}
            target={
              affinityTarget
                ? {
                    rule_name: affinityTarget.rule_name || '',
                    using_group:
                      affinityTarget.using_group ||
                      affinityTarget.selected_group ||
                      '',
                    key_hint: affinityTarget.key_hint || '',
                    key_fp: affinityTarget.key_fp || '',
                  }
                : null
            }
          />
        </>
      )}
    </>
  )
}

export function UsageLogs() {
  return (
    <UsageLogsProvider>
      <UsageLogsContent />
    </UsageLogsProvider>
  )
}
