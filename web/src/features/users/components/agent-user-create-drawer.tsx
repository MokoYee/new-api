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
import { zodResolver } from '@hookform/resolvers/zod'
import { RefreshCw } from 'lucide-react'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  SideDrawerSection,
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Switch } from '@/components/ui/switch'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'

import { createAgentManagedUser } from '../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES } from '../constants'
import {
  agentManagedUserFormSchema,
  AGENT_MANAGED_USER_FORM_DEFAULT_VALUES,
  generateRandomPassword,
  type AgentManagedUserFormValues,
} from '../lib'

interface AgentUserCreateDrawerProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  onSuccess: () => void
}

export function AgentUserCreateDrawer(props: AgentUserCreateDrawerProps) {
  const { t } = useTranslation()
  const [isSubmitting, setIsSubmitting] = useState(false)
  const form = useForm<AgentManagedUserFormValues>({
    resolver: zodResolver(agentManagedUserFormSchema),
    defaultValues: AGENT_MANAGED_USER_FORM_DEFAULT_VALUES,
  })

  const handleOpenChange = (open: boolean) => {
    props.onOpenChange(open)
    if (!open) form.reset(AGENT_MANAGED_USER_FORM_DEFAULT_VALUES)
  }

  const handleGeneratePassword = () => {
    form.setValue('password', generateRandomPassword(), {
      shouldDirty: true,
      shouldTouch: true,
      shouldValidate: true,
    })
    form.clearErrors('password')
    toast.success(t('Random password generated'))
  }

  const handleSubmit = async (values: AgentManagedUserFormValues) => {
    setIsSubmitting(true)
    try {
      const result = await createAgentManagedUser({
        username: values.username.trim(),
        display_name: values.display_name?.trim() || values.username.trim(),
        password: values.password,
      })
      if (!result.success) {
        toast.error(result.message || t(ERROR_MESSAGES.CREATE_FAILED))
        return
      }
      toast.success(t(SUCCESS_MESSAGES.USER_CREATED))
      handleOpenChange(false)
      props.onSuccess()
    } catch {
      toast.error(t(ERROR_MESSAGES.UNEXPECTED))
    } finally {
      setIsSubmitting(false)
    }
  }

  return (
    <Sheet open={props.open} onOpenChange={handleOpenChange}>
      <SheetContent className={sideDrawerContentClassName('sm:max-w-[520px]')}>
        <SheetHeader className={sideDrawerHeaderClassName()}>
          <SheetTitle>{t('Add User')}</SheetTitle>
          <SheetDescription>
            {t('Create a managed user account.')}
          </SheetDescription>
        </SheetHeader>
        <Form {...form}>
          <form
            id='agent-user-form'
            className={sideDrawerFormClassName()}
            onSubmit={form.handleSubmit(handleSubmit)}
          >
            <SideDrawerSection>
              <FormField
                control={form.control}
                name='username'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Username')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        autoComplete='off'
                        placeholder={t('Enter username')}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='display_name'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Display Name')}</FormLabel>
                    <FormControl>
                      <Input {...field} placeholder={t('Enter display name')} />
                    </FormControl>
                    <FormDescription>
                      {t('Leave empty to use username')}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='password'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Password')}</FormLabel>
                    <div className='flex gap-2'>
                      <FormControl>
                        <Input
                          {...field}
                          type='text'
                          autoComplete='new-password'
                          className='flex-1'
                          placeholder={t('Enter password (8-20 characters)')}
                        />
                      </FormControl>
                      <Tooltip>
                        <TooltipTrigger
                          render={
                            <Button
                              type='button'
                              variant='outline'
                              size='icon'
                              className='shrink-0'
                              onClick={handleGeneratePassword}
                              aria-label={t('Generate random password')}
                            />
                          }
                        >
                          <RefreshCw />
                        </TooltipTrigger>
                        <TooltipContent>
                          {t('Generate random password')}
                        </TooltipContent>
                      </Tooltip>
                    </div>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormItem className='flex flex-row items-center justify-between gap-3 rounded-lg border p-3 opacity-70'>
                <FormLabel className='cursor-not-allowed'>
                  {t('Require password change')}
                </FormLabel>
                <FormControl>
                  <Switch
                    checked
                    disabled
                    aria-label={t('Require password change')}
                  />
                </FormControl>
              </FormItem>
            </SideDrawerSection>
          </form>
        </Form>
        <SheetFooter className={sideDrawerFooterClassName()}>
          <SheetClose render={<Button variant='outline' />}>
            {t('Cancel')}
          </SheetClose>
          <Button form='agent-user-form' type='submit' disabled={isSubmitting}>
            {isSubmitting ? t('Creating...') : t('Create')}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}
