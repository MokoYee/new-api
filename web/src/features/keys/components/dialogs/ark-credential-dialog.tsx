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
import axios from 'axios'
import { KeyRound, Loader2, RotateCw, ShieldAlert } from 'lucide-react'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Skeleton } from '@/components/ui/skeleton'
import { formatTimestampToDate } from '@/lib/format'

import {
  createArkCredential,
  getArkCredential,
  rotateArkCredential,
} from '../../api'
import { ERROR_MESSAGES } from '../../constants'
import type {
  ApiKey,
  ArkCredentialMetadata,
  ArkCredentialSecret,
} from '../../types'

type ArkCredentialDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  apiKey: ApiKey | null
}

type CredentialFieldProps = {
  label: string
  value: string
  copyLabel: string
}

function getRequestErrorMessage(error: unknown, fallback: string): string {
  if (!axios.isAxiosError<{ message?: unknown }>(error)) return fallback
  const message = error.response?.data?.message
  return typeof message === 'string' && message.trim() ? message : fallback
}

function CredentialField(props: CredentialFieldProps) {
  return (
    <div className='space-y-1.5'>
      <div className='text-muted-foreground text-xs font-medium'>
        {props.label}
      </div>
      <div className='bg-muted/60 flex min-w-0 items-center gap-2 rounded-lg border px-3 py-2'>
        <code className='min-w-0 flex-1 text-xs leading-5 break-all'>
          {props.value}
        </code>
        <CopyButton
          value={props.value}
          variant='ghost'
          size='icon'
          className='size-7'
          tooltip={props.copyLabel}
          aria-label={props.copyLabel}
        />
      </div>
    </div>
  )
}

export function ArkCredentialDialog(props: ArkCredentialDialogProps) {
  const { t } = useTranslation()
  const apiKeyId = props.apiKey?.id
  const [metadata, setMetadata] = useState<ArkCredentialMetadata | null>(null)
  const [createdCredential, setCreatedCredential] =
    useState<ArkCredentialSecret | null>(null)
  const [isLoading, setIsLoading] = useState(false)
  const [isCreating, setIsCreating] = useState(false)
  const [isRotateConfirmOpen, setIsRotateConfirmOpen] = useState(false)
  const [loadError, setLoadError] = useState('')
  const [createError, setCreateError] = useState('')
  const requestSequence = useRef(0)

  const loadCredential = useCallback(async () => {
    if (!apiKeyId) return

    const sequence = ++requestSequence.current
    setIsLoading(true)
    setLoadError('')
    setMetadata(null)
    setCreatedCredential(null)

    try {
      const result = await getArkCredential(apiKeyId)
      if (sequence !== requestSequence.current) return
      if (
        result.success &&
        result.data &&
        (!result.data.exists || result.data.access_key)
      ) {
        setMetadata(result.data)
        return
      }
      setLoadError(result.message || t(ERROR_MESSAGES.UNEXPECTED))
    } catch (error) {
      if (sequence === requestSequence.current) {
        setLoadError(
          getRequestErrorMessage(error, t(ERROR_MESSAGES.UNEXPECTED))
        )
      }
    } finally {
      if (sequence === requestSequence.current) setIsLoading(false)
    }
  }, [apiKeyId, t])

  useEffect(() => {
    if (!props.open || !apiKeyId) {
      requestSequence.current++
      setMetadata(null)
      setCreatedCredential(null)
      setIsLoading(false)
      setIsCreating(false)
      setIsRotateConfirmOpen(false)
      setLoadError('')
      setCreateError('')
      return
    }

    void loadCredential()
  }, [apiKeyId, loadCredential, props.open])

  const handleCreate = async () => {
    if (!apiKeyId || isCreating) return

    setIsCreating(true)
    setCreateError('')
    try {
      const result = await createArkCredential(apiKeyId)
      if (result.success && result.data?.access_key && result.data.secret_key) {
        setCreatedCredential(result.data)
        setMetadata({
          exists: true,
          access_key: result.data.access_key,
          created_time: result.data.created_time,
        })
        return
      }
      setCreateError(result.message || t(ERROR_MESSAGES.UNEXPECTED))
    } catch (error) {
      setCreateError(
        getRequestErrorMessage(error, t(ERROR_MESSAGES.UNEXPECTED))
      )
    } finally {
      setIsCreating(false)
    }
  }

  const handleRotate = async () => {
    if (!apiKeyId || !metadata?.access_key || isCreating) return

    setIsCreating(true)
    setCreateError('')
    try {
      const result = await rotateArkCredential(apiKeyId, metadata.access_key)
      if (result.success && result.data?.access_key && result.data.secret_key) {
        setCreatedCredential(result.data)
        setMetadata({
          exists: true,
          access_key: result.data.access_key,
          created_time: result.data.created_time,
        })
        setIsRotateConfirmOpen(false)
        return
      }
      setCreateError(result.message || t(ERROR_MESSAGES.UNEXPECTED))
    } catch (error) {
      setCreateError(
        getRequestErrorMessage(error, t(ERROR_MESSAGES.UNEXPECTED))
      )
    } finally {
      setIsRotateConfirmOpen(false)
      setIsCreating(false)
    }
  }

  const handleOpenChange = (open: boolean) => {
    // 生成请求可能已在服务端成功，响应返回前也不能允许关闭，否则一次展示的 SK 会永久丢失。
    if (!open && (isCreating || createdCredential)) return
    props.onOpenChange(open)
  }

  const handleSaved = () => {
    setCreatedCredential(null)
    props.onOpenChange(false)
  }

  const accessKey = createdCredential?.access_key ?? metadata?.access_key
  const createdTime = createdCredential?.created_time ?? metadata?.created_time
  const combinedCredential = createdCredential
    ? `${createdCredential.access_key}\n${createdCredential.secret_key}`
    : ''

  let content = null
  if (isLoading) {
    content = (
      <div className='space-y-3' aria-label={t('Loading credentials')}>
        <Skeleton className='h-5 w-32' />
        <Skeleton className='h-10 w-full' />
        <Skeleton className='h-16 w-full' />
      </div>
    )
  } else if (loadError) {
    content = (
      <Alert variant='destructive'>
        <AlertTitle>{t('Unable to load credentials')}</AlertTitle>
        <AlertDescription className='mt-2 space-y-2'>
          <p>{loadError}</p>
          <Button variant='outline' size='sm' onClick={loadCredential}>
            {t('Try again')}
          </Button>
        </AlertDescription>
      </Alert>
    )
  } else if (metadata && !metadata.exists) {
    content = (
      <div className='space-y-4'>
        <div className='flex items-start gap-3 py-1'>
          <div className='bg-muted text-muted-foreground flex size-9 shrink-0 items-center justify-center rounded-md'>
            <KeyRound className='size-4' aria-hidden='true' />
          </div>
          <div className='min-w-0 space-y-1'>
            <p className='text-sm font-medium'>
              {t('Credentials have not been created')}
            </p>
            <p className='text-muted-foreground text-sm leading-5'>
              {t(
                'Each API key keeps one active credential. The Secret Key is shown only when created.'
              )}
            </p>
          </div>
        </div>
        {createError ? (
          <Alert variant='destructive'>
            <AlertDescription>{createError}</AlertDescription>
          </Alert>
        ) : null}
        <Button
          className='w-full sm:w-auto'
          onClick={handleCreate}
          disabled={isCreating}
        >
          {isCreating ? <Loader2 className='animate-spin' /> : <KeyRound />}
          {isCreating ? t('Creating...') : t('Create credentials')}
        </Button>
      </div>
    )
  } else if (metadata?.exists && accessKey) {
    content = (
      <div className='space-y-4'>
        {createdCredential && (
          <Alert>
            <ShieldAlert />
            <AlertTitle>{t('Save the Secret Key now')}</AlertTitle>
            <AlertDescription>
              {t(
                'The Secret Key is shown only once and cannot be retrieved later.'
              )}
            </AlertDescription>
          </Alert>
        )}
        <CredentialField
          label={t('Access Key')}
          value={accessKey}
          copyLabel={t('Copy Access Key')}
        />
        {createdCredential ? (
          <CredentialField
            label={t('Secret Key')}
            value={createdCredential.secret_key}
            copyLabel={t('Copy Secret Key')}
          />
        ) : null}
        {createdTime ? (
          <p className='text-muted-foreground text-xs'>
            {t('Created at')}: {formatTimestampToDate(createdTime)}
          </p>
        ) : null}
        {!createdCredential ? (
          <>
            {createError ? (
              <Alert variant='destructive'>
                <AlertDescription>{createError}</AlertDescription>
              </Alert>
            ) : null}
            <Button
              variant='outline'
              onClick={() => setIsRotateConfirmOpen(true)}
            >
              <RotateCw />
              {t('Regenerate AK/SK')}
            </Button>
          </>
        ) : null}
      </div>
    )
  }

  return (
    <Dialog open={props.open} onOpenChange={handleOpenChange}>
      <DialogContent
        className='sm:max-w-lg'
        showCloseButton={!isCreating && !createdCredential}
      >
        <DialogHeader>
          <DialogTitle>{t('Ark AK/SK')}</DialogTitle>
        </DialogHeader>
        {content}
        {createdCredential ? (
          <DialogFooter>
            <Button onClick={handleSaved}>{t('I have saved it')}</Button>
            <CopyButton
              value={combinedCredential}
              variant='outline'
              size='default'
              aria-label={t('Copy all credentials')}
            >
              {t('Copy all')}
            </CopyButton>
          </DialogFooter>
        ) : null}
      </DialogContent>
      <ConfirmDialog
        open={isRotateConfirmOpen}
        onOpenChange={(open) => {
          if (!open && isCreating) return
          setIsRotateConfirmOpen(open)
        }}
        title={t('Regenerate AK/SK?')}
        desc={t(
          'The current AK/SK will stop working immediately. The new Secret Key will be shown only once.'
        )}
        confirmText={isCreating ? t('Generating...') : t('Regenerate')}
        destructive
        isLoading={isCreating}
        handleConfirm={handleRotate}
      />
    </Dialog>
  )
}
