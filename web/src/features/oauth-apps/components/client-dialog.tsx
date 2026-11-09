import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { handleServerError } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { oauthAppsApi } from '../api'
import { clientSchema, type ClientFormValues } from '../lib/schema'
import { verificationContext } from '../lib/verification'
import type { ClientResult, OAuthClient } from '../types'

export function ClientDialog(props: {
  client: OAuthClient | null
  onClose: () => void
  onSecret: (result: ClientResult) => void
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const sessionID = useAuthStore((state) => state.auth.session?.sid)
  const [key] = useState(() => crypto.randomUUID())
  const form = useForm<ClientFormValues>({
    resolver: zodResolver(clientSchema),
    defaultValues: {
      name: props.client?.name ?? '',
      description: props.client?.description ?? '',
      homepage: props.client?.homepage ?? '',
      logo_url: props.client?.logo_url ?? '',
      callbacks: props.client?.redirect_uris.join('\n') ?? '',
      enabled: props.client?.enabled ?? true,
      allow_personal_token:
        props.client?.scopes.includes('personal_token') ?? false,
    },
  })
  const save = useMutation({
    mutationFn: async (values: ClientFormValues) => {
      const data = {
        name: values.name,
        description: values.description,
        homepage: values.homepage,
        logo_url: values.logo_url,
        enabled: values.enabled,
        allow_personal_token: values.allow_personal_token,
        redirect_uris: values.callbacks.split('\n').filter(Boolean),
        revision: props.client?.revision,
      }
      const context = await verificationContext(
        data,
        props.client?.client_id ?? '',
        props.client ? 'update' : 'create'
      )
      const proof = await verification.requestVerification({
        scope: 'sso.client.manage',
        context,
      })
      if (!proof || useAuthStore.getState().auth.session?.sid !== sessionID) {
        return false
      }
      const result = await oauthAppsApi.save(
        props.client,
        data,
        key,
        proof.proof_token
      )
      if (useAuthStore.getState().auth.session?.sid !== sessionID) return false
      // 明文密钥只进入一次性展示状态，不能成为 React Query mutation 的缓存结果。
      if ('client_secret' in result) props.onSecret(result)
      return true
    },
    onError: (error) => {
      if (getServerErrorMessage(error) === 'Application name already exists') {
        form.setError('name', {
          type: 'duplicate',
          message: t('Application name already exists'),
        })
        return
      }
      handleServerError(error)
    },
    onSuccess: (saved) => {
      if (!saved) return
      void queryClient.invalidateQueries({ queryKey: ['oauth-apps'] })
      props.onClose()
    },
  })
  return (
    <>
      <Dialog
        open
        onOpenChange={(open) => {
          if (!open && !save.isPending) props.onClose()
        }}
        title={
          props.client
            ? t('Edit OAuth application')
            : t('Create OAuth application')
        }
        description={t('Only authorization code with PKCE is supported.')}
        footer={
          <>
            <Button
              variant='outline'
              disabled={save.isPending}
              onClick={props.onClose}
            >
              {t('Cancel')}
            </Button>
            <Button
              form='oauth-client-form'
              type='submit'
              disabled={save.isPending}
            >
              {t('Save')}
            </Button>
          </>
        }
      >
        <form
          id='oauth-client-form'
          className='space-y-4'
          onSubmit={form.handleSubmit((values) => save.mutate(values))}
        >
          {(
            [
              'name',
              'homepage',
              'logo_url',
              'description',
              'callbacks',
            ] as const
          ).map((field) => {
            const labels = {
              name: t('Application name'),
              homepage: t('Homepage'),
              logo_url: t('Application icon URL'),
              description: t('Description'),
              callbacks: t('Callback URLs (one per line)'),
            }
            return (
              <div key={field} className='space-y-2'>
                <Label htmlFor={`oauth-${field}`}>{labels[field]}</Label>
                {field === 'callbacks' || field === 'description' ? (
                  <Textarea
                    id={`oauth-${field}`}
                    {...form.register(field)}
                    aria-invalid={!!form.formState.errors[field]}
                  />
                ) : (
                  <Input
                    id={`oauth-${field}`}
                    {...form.register(field)}
                    aria-invalid={!!form.formState.errors[field]}
                  />
                )}
                {form.formState.errors[field] && (
                  <p role='alert' className='text-destructive text-sm'>
                    {form.formState.errors[field]?.type === 'duplicate'
                      ? form.formState.errors[field]?.message
                      : t(
                          'Check the application details and use exact HTTPS URLs.'
                        )}
                  </p>
                )}
              </div>
            )
          })}
          <fieldset className='space-y-3 rounded-lg border p-4'>
            <legend className='px-1 text-sm font-medium'>
              {t('Permissions')}
            </legend>
            <div className='flex items-center gap-2'>
              <Checkbox
                id='oauth-profile'
                checked
                disabled
                className='opacity-50 grayscale'
              />
              <Label htmlFor='oauth-profile' className='text-muted-foreground'>
                {t('User information')}
              </Label>
            </div>
            <div className='flex items-center gap-2'>
              <Checkbox
                id='oauth-personal-token'
                checked={form.watch('allow_personal_token')}
                onCheckedChange={(checked) =>
                  form.setValue('allow_personal_token', checked)
                }
              />
              <Label htmlFor='oauth-personal-token'>
                {t('Personal system token')}
              </Label>
            </div>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Allows retrieving or creating a personal system token after user authorization.'
              )}
            </p>
          </fieldset>
          <div className='flex items-center justify-between'>
            <Label htmlFor='oauth-enabled'>{t('Enabled')}</Label>
            <Switch
              id='oauth-enabled'
              checked={form.watch('enabled')}
              onCheckedChange={(checked) => form.setValue('enabled', checked)}
            />
          </div>
        </form>
      </Dialog>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
