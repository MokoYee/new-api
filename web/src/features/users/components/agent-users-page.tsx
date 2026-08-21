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
import { Plus } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'

import { AgentUserCreateDrawer } from './agent-user-create-drawer'
import { AgentUsersTable } from './agent-users-table'

export function AgentUsersPage() {
  const { t } = useTranslation()
  const [createOpen, setCreateOpen] = useState(false)
  const [refreshTrigger, setRefreshTrigger] = useState(0)

  return (
    <>
      <SectionPageLayout fixedContent>
        <SectionPageLayout.Title>{t('Sub-accounts')}</SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <Button size='sm' onClick={() => setCreateOpen(true)}>
            <Plus />
            {t('Add Sub-account')}
          </Button>
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <AgentUsersTable refreshTrigger={refreshTrigger} />
        </SectionPageLayout.Content>
      </SectionPageLayout>
      <AgentUserCreateDrawer
        open={createOpen}
        onOpenChange={setCreateOpen}
        onSuccess={() => setRefreshTrigger((current) => current + 1)}
      />
    </>
  )
}
