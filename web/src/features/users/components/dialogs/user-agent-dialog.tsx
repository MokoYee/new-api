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
import { useQuery } from '@tanstack/react-query'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Combobox } from '@/components/ui/combobox'

import { assignUserAgent, searchUsers } from '../../api'
import { ERROR_MESSAGES, isUserDeleted } from '../../constants'
import type { User } from '../../types'

interface UserAgentDialogProps {
  user: User
  open: boolean
  onOpenChange: (open: boolean) => void
  onSuccess: () => void
}

export function UserAgentDialog(props: UserAgentDialogProps) {
  const { t } = useTranslation()
  const [selectedAgentId, setSelectedAgentId] = useState(
    String(props.user.agent_id || 0)
  )
  const [isSubmitting, setIsSubmitting] = useState(false)
  const canOnlyUnassign = isUserDeleted(props.user)
  const { data, isLoading } = useQuery({
    queryKey: ['active-agent-options'],
    queryFn: async () =>
      searchUsers({ role: '5', status: '1', p: 1, page_size: 100 }),
    enabled: props.open && !canOnlyUnassign,
    staleTime: 60_000,
  })

  useEffect(() => {
    if (props.open) setSelectedAgentId(String(props.user.agent_id || 0))
  }, [props.open, props.user.agent_id])

  const options = useMemo(() => {
    const items = [
      { value: '0', label: t('No Main Account') },
      ...(canOnlyUnassign
        ? []
        : (data?.data?.items || []).map((agent) => ({
            value: String(agent.id),
            label: agent.display_name
              ? `${agent.display_name} (${agent.username}) #${agent.id}`
              : `${agent.username} #${agent.id}`,
          }))),
    ]
    const currentAgentId = String(props.user.agent_id || 0)
    if (
      currentAgentId !== '0' &&
      !items.some((option) => option.value === currentAgentId)
    ) {
      items.push({
        value: currentAgentId,
        label: `${t('Main Account')} #${currentAgentId}`,
      })
    }
    return items
  }, [canOnlyUnassign, data?.data?.items, props.user.agent_id, t])

  const handleConfirm = async () => {
    const agentId = Number(selectedAgentId)
    if (!Number.isInteger(agentId) || agentId < 0) return
    setIsSubmitting(true)
    try {
      const result = await assignUserAgent({
        userId: props.user.id,
        agentId,
      })
      if (!result.success) {
        toast.error(result.message || t('Failed to assign main account'))
        return
      }
      toast.success(t('Main account assignment updated'))
      props.onOpenChange(false)
      props.onSuccess()
    } catch {
      toast.error(t(ERROR_MESSAGES.UNEXPECTED))
    } finally {
      setIsSubmitting(false)
    }
  }

  return (
    <ConfirmDialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Assign Main Account')}
      desc={t('Assign a main account to {{username}}.', {
        username: props.user.username,
      })}
      confirmText={t('Confirm')}
      isLoading={isSubmitting}
      disabled={isLoading || (canOnlyUnassign && selectedAgentId !== '0')}
      handleConfirm={handleConfirm}
    >
      <Combobox
        options={options}
        value={selectedAgentId}
        onValueChange={(value) => value !== null && setSelectedAgentId(value)}
        placeholder={t('Select a main account')}
        searchPlaceholder={t('Search main accounts...')}
        emptyText={t('No main accounts found')}
        openOnFocus
      />
    </ConfirmDialog>
  )
}
