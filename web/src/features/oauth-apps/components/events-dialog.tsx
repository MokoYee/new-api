import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

import { oauthAppsApi } from '../api'
import type { OAuthClient } from '../types'

const eventLabels: Record<string, string> = {
  consent_viewed: 'Viewed authorization',
  consent_approved: 'Allowed authorization',
  consent_denied: 'Cancelled authorization',
  token_issued: 'Token issued',
  personal_token_create: 'Created or retrieved personal system token',
  code_replayed: 'Blocked code replay',
  client_created: 'Created application',
  client_updated: 'Updated application',
  secret_rotated: 'Rotated client secret',
}

export function EventsDialog(props: {
  client: OAuthClient | null
  onClose: () => void
}) {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const [draft, setDraft] = useState({ username: '', start: '', end: '' })
  const [filters, setFilters] = useState<Record<string, string | number>>({})
  const query = useQuery({
    queryKey: ['oauth-apps', 'events', props.client?.client_id, page, filters],
    queryFn: () =>
      oauthAppsApi.events({
        ...filters,
        page,
        client_id: props.client?.client_id ?? '',
      }),
  })
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={t('Authorization logs')}
      description={props.client?.name}
      contentClassName='sm:max-w-5xl'
    >
      <form
        className='mb-4 grid gap-3 sm:grid-cols-4'
        onSubmit={(event) => {
          event.preventDefault()
          setPage(1)
          setFilters({
            username: draft.username,
            ...(draft.start
              ? {
                  start_time: Math.floor(
                    new Date(draft.start).getTime() / 1000
                  ),
                }
              : {}),
            ...(draft.end
              ? { end_time: Math.floor(new Date(draft.end).getTime() / 1000) }
              : {}),
          })
        }}
      >
        <div className='space-y-1'>
          <Label htmlFor='event-username'>{t('Username')}</Label>
          <Input
            id='event-username'
            value={draft.username}
            onChange={(event) =>
              setDraft({ ...draft, username: event.target.value })
            }
          />
        </div>
        <div className='space-y-1'>
          <Label htmlFor='event-start'>{t('Start time')}</Label>
          <Input
            id='event-start'
            type='datetime-local'
            value={draft.start}
            onChange={(event) =>
              setDraft({ ...draft, start: event.target.value })
            }
          />
        </div>
        <div className='space-y-1'>
          <Label htmlFor='event-end'>{t('End time')}</Label>
          <Input
            id='event-end'
            type='datetime-local'
            value={draft.end}
            onChange={(event) =>
              setDraft({ ...draft, end: event.target.value })
            }
          />
        </div>
        <Button className='self-end' type='submit'>
          {t('Search')}
        </Button>
      </form>
      {query.isPending && <LoadingState />}
      {query.isError && <ErrorState onRetry={() => void query.refetch()} />}
      {query.data && (
        <>
          <StaticDataTable
            data={query.data.items}
            getRowKey={(row) => row.id}
            emptyContent={t('No authorization records yet.')}
            columns={[
              {
                id: 'app',
                header: t('Application name'),
                cell: (row) => row.client_name,
              },
              {
                id: 'user',
                header: t('Username'),
                cell: (row) => row.username || '—',
              },
              {
                id: 'action',
                header: t('Action'),
                cell: (row) => t(eventLabels[row.action] ?? row.action),
              },
              { id: 'ip', header: t('IP Address'), cell: (row) => row.ip },
              {
                id: 'time',
                header: t('Time'),
                cell: (row) => new Date(row.created_at * 1000).toLocaleString(),
              },
              {
                id: 'agent',
                header: t('User Agent'),
                cellClassName: 'max-w-48 break-all whitespace-normal',
                cell: (row) => row.user_agent,
              },
            ]}
          />
          <div className='mt-4 flex items-center justify-end gap-3'>
            <Button
              variant='outline'
              disabled={page === 1}
              onClick={() => setPage(page - 1)}
            >
              {t('Previous')}
            </Button>
            <span className='text-muted-foreground text-sm'>
              {page} / {Math.max(1, Math.ceil(query.data.total / 20))}
            </span>
            <Button
              variant='outline'
              disabled={page * 20 >= query.data.total}
              onClick={() => setPage(page + 1)}
            >
              {t('Next')}
            </Button>
          </div>
        </>
      )}
    </Dialog>
  )
}
