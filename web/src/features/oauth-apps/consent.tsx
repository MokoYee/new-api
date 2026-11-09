import { useMutation, useQuery } from '@tanstack/react-query'
import { Globe, Info, ShieldCheck, UserRound } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { useAuthStore } from '@/stores/auth-store'

import { oauthAppsApi } from './api'
import type { Interaction } from './types'

// 外部回调只能使用服务器从已注册地址生成的结果；页面不读取任意 redirectUrl。
export function OAuthConsent(props: { request: string }) {
  const { t } = useTranslation()
  const sessionID = useAuthStore((state) => state.auth.session?.sid)
  const query = useQuery({
    queryKey: ['oauth-consent', props.request, sessionID],
    queryFn: () => oauthAppsApi.interaction(props.request),
    retry: false,
    staleTime: 0,
    gcTime: 0,
    refetchOnWindowFocus: false,
  })
  if (query.isPending) return <LoadingState />
  if (query.isError || !query.data) {
    return (
      <ErrorState
        title={t('Authorization unavailable')}
        description={t(
          'The request expired or the application changed. Start sign-in again from the application.'
        )}
      />
    )
  }
  return (
    <ConsentDetails
      key={`${props.request}:${sessionID}`}
      request={props.request}
      interaction={query.data}
    />
  )
}

function ConsentDetails(props: { request: string; interaction: Interaction }) {
  const { t } = useTranslation()
  const [expired, setExpired] = useState(
    props.interaction.expires_at * 1000 <= Date.now()
  )
  useEffect(() => {
    const timer = window.setTimeout(
      () => setExpired(true),
      Math.max(0, props.interaction.expires_at * 1000 - Date.now())
    )
    return () => window.clearTimeout(timer)
  }, [props.interaction.expires_at])
  const decision = useMutation({
    mutationFn: (allow: boolean) =>
      oauthAppsApi.decide(props.request, allow, props.interaction.csrf_token),
    // 完整页面跳转是 OAuth 协议要求；目标已在服务端按客户端白名单生成。
    onSuccess: (result) => window.location.assign(result.redirect_uri),
  })
  const client = props.interaction.client
  return (
    <main className='bg-background flex min-h-svh items-center justify-center px-4 py-12'>
      <meta name='referrer' content='no-referrer' />
      <div className='w-full max-w-lg space-y-6'>
        <header className='flex flex-col items-center gap-4 text-center'>
          {client.logo_url ? (
            <img
              src={client.logo_url}
              alt=''
              referrerPolicy='no-referrer'
              className='bg-muted size-20 rounded-2xl border object-cover'
            />
          ) : (
            <div className='bg-muted flex size-20 items-center justify-center rounded-2xl border'>
              <ShieldCheck aria-hidden='true' className='size-10' />
            </div>
          )}
          <h1 className='max-w-full text-3xl font-semibold break-words'>
            {client.name}
          </h1>
          <p className='text-muted-foreground text-lg'>
            {t('Requests access to your {{system}} account', {
              system: props.interaction.system_name,
            })}
          </p>
        </header>
        <section className='bg-card flex items-center gap-4 rounded-2xl border p-5'>
          <UserRound
            aria-hidden='true'
            className='text-muted-foreground size-8 shrink-0'
          />
          <div className='min-w-0'>
            <p className='text-muted-foreground text-sm'>
              {t('Current account')}
            </p>
            <p className='mt-1 font-medium break-words'>
              {props.interaction.username}
            </p>
          </div>
        </section>
        <section className='bg-card space-y-5 rounded-2xl border p-5'>
          <h2 className='font-medium'>{t('Application information')}</h2>
          {client.homepage && (
            <div className='flex items-start gap-3'>
              <Globe
                aria-hidden='true'
                className='text-muted-foreground mt-0.5 size-4 shrink-0'
              />
              <a
                href={client.homepage}
                target='_blank'
                rel='noopener noreferrer'
                className='text-primary text-sm break-all underline-offset-4 hover:underline'
              >
                {client.homepage}
              </a>
            </div>
          )}
          {client.description && (
            <div className='flex items-start gap-3'>
              <Info
                aria-hidden='true'
                className='text-muted-foreground mt-0.5 size-4 shrink-0'
              />
              <p className='text-muted-foreground text-sm break-words whitespace-pre-wrap'>
                {client.description}
              </p>
            </div>
          )}
          <div className='border-t pt-5'>
            <p className='font-medium'>{t('Requested permissions')}</p>
            <p className='text-muted-foreground mt-2 text-sm'>
              {t('This application requests your user information.')}
            </p>
          </div>
        </section>
        {(expired || decision.isError) && (
          <p role='alert' className='text-destructive text-sm'>
            {t(
              'Authorization could not be completed. Start sign-in again from the application.'
            )}
          </p>
        )}
        <div className='flex gap-3'>
          <Button
            className='flex-1'
            size='lg'
            variant='outline'
            disabled={expired || decision.isPending || decision.isSuccess}
            onClick={() => decision.mutate(false)}
          >
            {t('Cancel')}
          </Button>
          <Button
            className='flex-1'
            size='lg'
            disabled={expired || decision.isPending || decision.isSuccess}
            onClick={() => decision.mutate(true)}
          >
            {t('Agree and continue')}
          </Button>
        </div>
      </div>
    </main>
  )
}
