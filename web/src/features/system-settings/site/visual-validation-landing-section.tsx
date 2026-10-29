import { zodResolver } from '@hookform/resolvers/zod'
import { useEffect, useMemo, useState } from 'react'
import type { Resolver } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import * as z from 'zod'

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
import { Switch } from '@/components/ui/switch'
import { LogUsernameFilterCombobox } from '@/features/usage-logs/components/log-username-filter-combobox'
import { api } from '@/lib/api'

import { FormDirtyIndicator } from '../components/form-dirty-indicator'
import { FormNavigationGuard } from '../components/form-navigation-guard'
import { SettingsForm } from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useSettingsForm } from '../hooks/use-settings-form'
import { useUpdateOption } from '../hooks/use-update-option'

type Props = {
  defaultValues: {
    VisualValidationLandingEnabled: boolean
    VisualValidationLandingHost: string
    VisualValidationLandingCompanyName: string
  }
}

const schema = z.object({
  VisualValidationLandingEnabled: z.boolean(),
  VisualValidationLandingHost: z.string(),
  VisualValidationLandingCompanyName: z.string(),
})

export function VisualValidationLandingSection(props: Props) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption({ showSuccessToast: false })
  const defaultValues = useMemo(
    () => ({
      VisualValidationLandingEnabled: Boolean(
        props.defaultValues.VisualValidationLandingEnabled
      ),
      VisualValidationLandingHost:
        props.defaultValues.VisualValidationLandingHost || '',
      VisualValidationLandingCompanyName:
        props.defaultValues.VisualValidationLandingCompanyName || '',
    }),
    [props.defaultValues]
  )
  const { form, handleSubmit, handleReset, isDirty, isSubmitting } =
    useSettingsForm({
      resolver: zodResolver(schema) as Resolver<z.infer<typeof schema>>,
      defaultValues,
      onSubmit: async (_data, changedFields) => {
        for (const [key, value] of Object.entries(changedFields)) {
          const result = await updateOption.mutateAsync({
            key,
            value:
              typeof value === 'boolean' ? String(value) : String(value ?? ''),
          })
          if (!result.success) return
        }
        updateOption.reset()
      },
    })
  const enabled = form.watch('VisualValidationLandingEnabled')
  const [users, setUsers] = useState<
    Array<{ user_id: number; username?: string; display_name?: string }>
  >([])
  const [selectedUser, setSelectedUser] = useState<
    { id: number; username: string } | undefined
  >()
  const loadUsers = async () => {
    const response = await api.get<{
      success: boolean
      data: Array<{ user_id: number; username?: string; display_name?: string }>
    }>('/api/visual-validation/whitelist')
    if (response.data.success) setUsers(response.data.data)
  }
  useEffect(() => {
    void loadUsers()
  }, [])
  const addUser = async () => {
    if (!selectedUser?.id) return
    await api.post('/api/visual-validation/whitelist', {
      user_id: selectedUser.id,
    })
    setSelectedUser(undefined)
    await loadUsers()
  }
  const removeUser = async (userId: number) => {
    await api.delete(`/api/visual-validation/whitelist/${userId}`)
    await loadUsers()
  }
  return (
    <>
      <FormNavigationGuard when={isDirty} />
      <SettingsSection title={t('Liveness authentication configuration')}>
        <Form {...form}>
          <SettingsForm onSubmit={handleSubmit}>
            <SettingsPageFormActions
              onSave={handleSubmit}
              onReset={handleReset}
              isSaving={isSubmitting || updateOption.isPending}
              isResetDisabled={!isDirty}
              saveLabel={t('Save')}
            />
            <FormDirtyIndicator isDirty={isDirty} />
            <FormField
              control={form.control}
              name='VisualValidationLandingEnabled'
              render={({ field }) => (
                <FormItem className='flex items-center justify-between rounded-lg border p-4'>
                  <div>
                    <FormLabel>
                      {t('Enable visual validation landing page')}
                    </FormLabel>
                    <FormDescription>
                      {t(
                        'When disabled, the API returns the original CallbackURL.'
                      )}
                    </FormDescription>
                  </div>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                </FormItem>
              )}
            />
            {enabled && (
              <>
                <FormField
                  control={form.control}
                  name='VisualValidationLandingCompanyName'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Certification company name')}</FormLabel>
                      <FormControl>
                        <Input
                          placeholder={t(
                            'Leave empty to hide the company name'
                          )}
                          {...field}
                        />
                      </FormControl>
                      <FormDescription>
                        {t(
                          'This name is used only on the liveness authentication page.'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                <FormField
                  control={form.control}
                  name='VisualValidationLandingHost'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Landing page host')}</FormLabel>
                      <FormControl>
                        <Input
                          placeholder={t(
                            'Leave empty to use the system address'
                          )}
                          {...field}
                        />
                      </FormControl>
                      <FormDescription>
                        {t(
                          'Use an HTTP(S) origin without a path. The request Host header is not used.'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                <FormItem>
                  <FormLabel>{t('Visual validation whitelist')}</FormLabel>
                  <div className='flex items-center gap-2'>
                    <div className='min-w-0 flex-1'>
                      <LogUsernameFilterCombobox
                        value={selectedUser?.username}
                        onValueChange={(username, userId) => {
                          if (username && userId)
                            setSelectedUser({ id: userId, username })
                          else setSelectedUser(undefined)
                        }}
                      />
                    </div>
                    <Button
                      type='button'
                      disabled={!selectedUser}
                      onClick={() => void addUser()}
                    >
                      {t('Add')}
                    </Button>
                  </div>
                  <div className='mt-3 space-y-2'>
                    {users.map((user) => (
                      <div
                        key={user.user_id}
                        className='flex items-center justify-between rounded-md border px-3 py-2 text-sm'
                      >
                        <span className='min-w-0 truncate'>
                          {user.username || user.display_name || user.user_id}{' '}
                          <span className='text-muted-foreground'>
                            ({user.user_id})
                          </span>
                        </span>
                        <Button
                          type='button'
                          variant='ghost'
                          size='sm'
                          onClick={() => void removeUser(user.user_id)}
                        >
                          {t('Remove')}
                        </Button>
                      </div>
                    ))}
                  </div>
                </FormItem>
              </>
            )}
          </SettingsForm>
        </Form>
      </SettingsSection>
    </>
  )
}
