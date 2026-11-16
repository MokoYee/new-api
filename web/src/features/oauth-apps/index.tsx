import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { useAuthStore } from '@/stores/auth-store'

import { oauthAppsApi } from './api'
import { ClientDialog } from './components/client-dialog'
import { EventsDialog } from './components/events-dialog'
import { verificationContext } from './lib/verification'
import type { ClientResult, OAuthClient } from './types'

export function OAuthApps() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const cancelVerification = verification.cancel
  const sessionID = useAuthStore((state) => state.auth.session?.sid)
  const [page, setPage] = useState(1)
  const [editing, setEditing] = useState<{ client: OAuthClient | null } | null>(
    null
  )
  const [logs, setLogs] = useState<{ client: OAuthClient | null } | null>(null)
  const [credentials, setCredentials] = useState<ClientResult | null>(null)
  const [rotation, setRotation] = useState<{
    client: OAuthClient
    key: string
  } | null>(null)
  const status = useQuery({
    queryKey: ['oauth-apps', 'status'],
    queryFn: oauthAppsApi.status,
  })
  useEffect(() => {
    setCredentials(null)
    cancelVerification()
  }, [sessionID, cancelVerification])
  const clients = useQuery({
    queryKey: ['oauth-apps', 'clients', page],
    queryFn: () => oauthAppsApi.clients(page),
  })
  const rotate = useMutation({
    mutationFn: async (target: NonNullable<typeof rotation>) => {
      const context = await verificationContext(
        {},
        target.client.client_id,
        'rotate'
      )
      const proof = await verification.requestVerification({
        scope: 'sso.client.manage',
        context,
      })
      if (!proof || useAuthStore.getState().auth.session?.sid !== sessionID) {
        return false
      }
      const result = await oauthAppsApi.rotate(
        target.client.client_id,
        target.key,
        proof.proof_token
      )
      if (useAuthStore.getState().auth.session?.sid !== sessionID) return false
      setCredentials(result)
      return true
    },
    onSuccess: (rotated) => {
      if (!rotated) return
      setRotation(null)
      void queryClient.invalidateQueries({ queryKey: ['oauth-apps'] })
    },
  })
  return (
    <main className='flex flex-col gap-6 p-4 md:p-6'>
      <div className='flex flex-wrap items-start justify-between gap-3'>
        <div>
          <h1 className='text-2xl font-semibold'>
            {t('OAuth application management')}
          </h1>
          <p className='text-muted-foreground mt-1 text-sm'>
            {t('Manage applications that use your account for sign-in.')}
          </p>
        </div>
        <div className='flex gap-2'>
          <Button variant='outline' onClick={() => setLogs({ client: null })}>
            {t('Authorization logs')}
          </Button>
          <Button onClick={() => setEditing({ client: null })}>
            {t('Create OAuth application')}
          </Button>
        </div>
      </div>
      {status.isError && <ErrorState onRetry={() => void status.refetch()} />}
      {status.data && (
        <div className='bg-muted/40 rounded-xl border p-4 text-sm'>
          {status.data.ready ? (
            <>
              <p className='font-medium'>{t('OIDC discovery URL')}</p>
              <div className='mt-2 flex items-center gap-2'>
                <code className='min-w-0 break-all'>
                  {status.data.discovery_url}
                </code>
                <CopyButton value={status.data.discovery_url ?? ''} />
              </div>
              <p className='text-muted-foreground mt-2'>
                {t('Only authorization code with PKCE is supported.')}
              </p>
            </>
          ) : (
            <>
              <p className='font-medium'>{t('SSO configuration required')}</p>
              <p className='text-muted-foreground mt-2 break-words'>
                {status.data.message}
              </p>
            </>
          )}
        </div>
      )}
      {clients.isPending && <LoadingState />}
      {clients.isError && <ErrorState onRetry={() => void clients.refetch()} />}
      {clients.data && (
        <>
          <StaticDataTable
            data={clients.data.items}
            getRowKey={(row) => row.client_id}
            emptyContent={t('No OAuth applications yet.')}
            columns={[
              {
                id: 'name',
                header: t('Application name'),
                cellClassName: 'max-w-64 break-words whitespace-normal',
                cell: (row) => (
                  <div>
                    <p className='font-medium'>{row.name}</p>
                    <p className='text-muted-foreground text-xs'>
                      {row.homepage}
                    </p>
                  </div>
                ),
              },
              {
                id: 'client',
                header: t('Client ID'),
                cell: (row) => (
                  <div className='flex items-center gap-1'>
                    <code className='text-xs'>{row.client_id}</code>
                    <CopyButton value={row.client_id} />
                  </div>
                ),
              },
              {
                id: 'status',
                header: t('Status'),
                cell: (row) => (row.enabled ? t('Enabled') : t('Disabled')),
              },
              {
                id: 'callbacks',
                header: t('Callback URLs'),
                cellClassName: 'max-w-72 break-all whitespace-normal',
                cell: (row) =>
                  row.redirect_uris.map((uri) => (
                    <p key={uri} className='text-xs'>
                      {uri}
                    </p>
                  )),
              },
              {
                id: 'actions',
                header: t('Actions'),
                cell: (row) => (
                  <div className='flex flex-wrap gap-1'>
                    <Button
                      size='sm'
                      variant='ghost'
                      onClick={() => setEditing({ client: row })}
                    >
                      {t('Edit')}
                    </Button>
                    <Button
                      size='sm'
                      variant='ghost'
                      onClick={() => setLogs({ client: row })}
                    >
                      {t('Authorization logs')}
                    </Button>
                    <Button
                      size='sm'
                      variant='ghost'
                      onClick={() =>
                        setRotation({ client: row, key: crypto.randomUUID() })
                      }
                    >
                      {t('Rotate secret')}
                    </Button>
                  </div>
                ),
              },
            ]}
          />
          <div className='flex items-center justify-end gap-3'>
            <Button
              variant='outline'
              disabled={page === 1}
              onClick={() => setPage(page - 1)}
            >
              {t('Previous')}
            </Button>
            <span className='text-muted-foreground text-sm'>
              {page} / {Math.max(1, Math.ceil(clients.data.total / 20))}
            </span>
            <Button
              variant='outline'
              disabled={page * 20 >= clients.data.total}
              onClick={() => setPage(page + 1)}
            >
              {t('Next')}
            </Button>
          </div>
        </>
      )}
      {editing && (
        <ClientDialog
          client={editing.client}
          onClose={() => setEditing(null)}
          onSecret={setCredentials}
        />
      )}
      {logs && (
        <EventsDialog client={logs.client} onClose={() => setLogs(null)} />
      )}
      <SecureVerificationDialog {...verification.dialogProps} />
      <ConfirmDialog
        open={!!rotation}
        onOpenChange={(open) => {
          if (!open && !rotate.isPending) setRotation(null)
        }}
        title={t('Rotate client secret')}
        desc={t(
          'The old secret and existing authorizations will stop working. Update the application configuration.'
        )}
        isLoading={rotate.isPending}
        handleConfirm={() => {
          if (rotation) rotate.mutate(rotation)
        }}
      />
      <Dialog
        open={!!credentials}
        onOpenChange={(open) => {
          if (!open) setCredentials(null)
        }}
        title={t('Client credentials')}
        description={t('The secret is shown only once. Store it securely.')}
        footer={
          credentials?.client_secret ? (
            <CopyButton
              value={`client_id: ${credentials.client.client_id}\nclient_secret: ${credentials.client_secret}`}
              variant='outline'
              size='default'
              aria-label={t('Copy all credentials')}
            >
              {t('Copy all')}
            </CopyButton>
          ) : null
        }
      >
        {credentials && (
          <div className='space-y-4'>
            <div className='space-y-2'>
              <p className='text-muted-foreground text-sm'>
                {t('OAuth Client ID')}
              </p>
              <code className='block break-all'>
                {credentials.client.client_id}
              </code>
            </div>
            {credentials.client_secret ? (
              <div className='space-y-2'>
                <p className='text-muted-foreground text-sm'>
                  {t('OAuth Client Secret')}
                </p>
                <code className='block break-all'>
                  {credentials.client_secret}
                </code>
              </div>
            ) : (
              <p>
                {t(
                  'This request was already processed. Rotate the secret if it was not saved.'
                )}
              </p>
            )}
          </div>
        )}
      </Dialog>
    </main>
  )
}
