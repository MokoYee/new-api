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
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import { updateUserRole } from '../../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES, USER_ROLE } from '../../constants'
import type { User } from '../../types'

interface UserRoleDialogProps {
  user: User
  open: boolean
  onOpenChange: (open: boolean) => void
  onSuccess: () => void
}

export function UserRoleDialog(props: UserRoleDialogProps) {
  const { t } = useTranslation()
  const [selectedRole, setSelectedRole] = useState(String(props.user.role))
  const [isSubmitting, setIsSubmitting] = useState(false)

  useEffect(() => {
    if (props.open) setSelectedRole(String(props.user.role))
  }, [props.open, props.user.role])

  const roleOptions = useMemo(
    () => [
      { value: String(USER_ROLE.USER), label: t('User') },
      { value: String(USER_ROLE.AGENT), label: t('Main Account') },
      { value: String(USER_ROLE.ADMIN), label: t('Admin') },
    ],
    [t]
  )

  const handleConfirm = async () => {
    const role = Number(selectedRole)
    const allowedRoles: number[] = [
      USER_ROLE.USER,
      USER_ROLE.AGENT,
      USER_ROLE.ADMIN,
    ]
    if (!allowedRoles.includes(role)) {
      return
    }
    setIsSubmitting(true)
    try {
      const result = await updateUserRole({ userId: props.user.id, role })
      if (!result.success) {
        toast.error(result.message || t(ERROR_MESSAGES.UPDATE_FAILED))
        return
      }
      toast.success(t(SUCCESS_MESSAGES.USER_UPDATED))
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
      className='gap-5 sm:max-w-md'
      title={t('Set Role')}
      desc={t('Set user role')}
      confirmText={t('Confirm')}
      isLoading={isSubmitting}
      disabled={selectedRole === String(props.user.role)}
      handleConfirm={handleConfirm}
    >
      <Select
        items={roleOptions}
        value={selectedRole}
        onValueChange={(value) => value !== null && setSelectedRole(value)}
      >
        <SelectTrigger className='w-full'>
          <SelectValue placeholder={t('Select a role')} />
        </SelectTrigger>
        <SelectContent alignItemWithTrigger={false}>
          <SelectGroup>
            {roleOptions.map((option) => (
              <SelectItem key={option.value} value={option.value}>
                {option.label}
              </SelectItem>
            ))}
          </SelectGroup>
        </SelectContent>
      </Select>
    </ConfirmDialog>
  )
}
