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
import { Copy, Eye, Loader2 } from 'lucide-react'
import { useFormContext } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { PasswordInput } from '@/components/password-input'
import { Button } from '@/components/ui/button'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { cn } from '@/lib/utils'

import { getKeyPromptForType, type ChannelFormValues } from '../../../lib'
import {
  getSeedanceChannelEditorConfig,
  SEEDANCE_CHANNEL_TYPES,
} from './seedance-channel-config'

type SeedanceEndpointFieldsProps = {
  channelType: number
  sensitiveLocked: boolean
}

type SeedanceCredentialFieldsProps = {
  channelType: number
  isEditing: boolean
  canRevealChannelKey: boolean
  channelKey: string | null
  isChannelKeyLoading: boolean
  isVerificationLoading: boolean
  onRevealKey: () => void
  onCopyKey: (key: string) => Promise<boolean>
}

type SavedCredentialRevealProps = {
  className?: string
  title: string
  description: string
  placeholder: string
  channelKey: string | null
  isLoading: boolean
  onReveal: () => void
  onCopy: (key: string) => Promise<boolean>
}

function SavedCredentialReveal(props: SavedCredentialRevealProps) {
  const { t } = useTranslation()

  return (
    <div
      className={cn(
        'border-border/60 flex flex-col gap-3 border-y border-dashed py-4',
        props.className
      )}
    >
      <div className='flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between'>
        <div>
          <p className='text-sm font-medium'>{props.title}</p>
          <p className='text-muted-foreground text-xs'>{props.description}</p>
        </div>
        <div className='flex items-center gap-2'>
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={props.onReveal}
            disabled={props.isLoading}
          >
            {props.isLoading ? (
              <Loader2 className='mr-2 h-4 w-4 animate-spin' />
            ) : (
              <Eye className='mr-2 h-4 w-4' />
            )}
            {t('Reveal key')}
          </Button>
          <Button
            type='button'
            variant='ghost'
            size='sm'
            onClick={() => {
              if (props.channelKey) void props.onCopy(props.channelKey)
            }}
            disabled={!props.channelKey}
          >
            <Copy className='mr-2 h-4 w-4' />
            {t('Copy')}
          </Button>
        </div>
      </div>
      <Input
        readOnly
        value={props.channelKey ?? ''}
        placeholder={props.placeholder}
        className='font-mono'
      />
    </div>
  )
}

function TurboVideoEndpointFields(props: { sensitiveLocked: boolean }) {
  const { t } = useTranslation()
  const form = useFormContext<ChannelFormValues>()

  return (
    <>
      <FormField
        control={form.control}
        name='base_url'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Video API Base URL *')}</FormLabel>
            <FormControl>
              <Input
                placeholder={t('e.g., https://your-video-api.example.com')}
                disabled={props.sensitiveLocked}
                {...field}
              />
            </FormControl>
            <FormDescription>
              {t('TurboVideo video task API endpoint.')}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='asset_base_url'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Material Base URL *')}</FormLabel>
            <FormControl>
              <Input
                placeholder={t('e.g., https://your-material-api.example.com')}
                {...field}
              />
            </FormControl>
            <FormDescription>
              {t(
                'Material library base URL for TurboVideo material, asset, and avatar APIs.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='video_cdn_base_url'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Video CDN Base URL')}</FormLabel>
            <FormControl>
              <Input placeholder={t('Optional HTTPS origin')} {...field} />
            </FormControl>
            <FormDescription>
              {t(
                'Replaces the source video host in successful TurboVideo task results.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
    </>
  )
}

function BytePlusDanceEndpointFields(props: { sensitiveLocked: boolean }) {
  const { t } = useTranslation()
  const form = useFormContext<ChannelFormValues>()

  return (
    <>
      <FormField
        control={form.control}
        name='base_url'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Video API Base URL *')}</FormLabel>
            <FormControl>
              <Input
                placeholder='https://ark.ap-southeast.bytepluses.com/api/v3'
                {...field}
              />
            </FormControl>
            <FormDescription>
              {t('Base URL for Ark video task requests.')}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='asset_base_url'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Material Base URL *')}</FormLabel>
            <FormControl>
              <Input
                placeholder='https://ark.ap-southeast-1.byteplusapi.com'
                {...field}
              />
            </FormControl>
            <FormDescription>
              {t('Base URL for Ark material group and asset requests.')}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='video_cdn_base_url'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Video CDN Base URL')}</FormLabel>
            <FormControl>
              <Input placeholder={t('Optional HTTPS origin')} {...field} />
            </FormControl>
            <FormDescription>
              {t(
                'Replaces the source video host in successful Ark task results.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='asset_region'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Unified Material Region')}</FormLabel>
            <FormControl>
              <Input placeholder='ap-southeast-1' {...field} />
            </FormControl>
            <FormDescription>
              {t(
                'Optional. Used for unified material routing and material request signing. Defaults to ap-southeast-1.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='asset_project_name'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Material ProjectName *')}</FormLabel>
            <FormControl>
              <Input
                placeholder='binbin-JC'
                disabled={props.sensitiveLocked}
                {...field}
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />
    </>
  )
}

function ECloudDanceEndpointFields(props: { sensitiveLocked: boolean }) {
  const { t } = useTranslation()
  const form = useFormContext<ChannelFormValues>()

  return (
    <>
      <FormField
        control={form.control}
        name='base_url'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Video API Base URL *')}</FormLabel>
            <FormControl>
              <Input
                placeholder='https://zhenze-huhehaote.cmecloud.cn/api/v3'
                disabled={props.sensitiveLocked}
                {...field}
              />
            </FormControl>
            <FormDescription>
              {t('Base URL for encrypted ECloudDance video task requests.')}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='asset_base_url'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Material Base URL *')}</FormLabel>
            <FormControl>
              <Input
                placeholder='https://ecloud.10086.cn'
                disabled={props.sensitiveLocked}
                {...field}
              />
            </FormControl>
            <FormDescription>
              {t('Base URL for ECloudDance material group and asset requests.')}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='asset_pool_id'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Material Pool ID *')}</FormLabel>
            <FormControl>
              <Input
                placeholder='CIDC-CORE-00'
                disabled={props.sensitiveLocked}
                {...field}
              />
            </FormControl>
            <FormDescription>
              {t('Pool ID sent with every ECloudDance material request.')}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
    </>
  )
}

function SeedanceBearerEndpointFields(props: {
  sensitiveLocked: boolean
  sharedEndpoint?: boolean
  hideMaterialRegion?: boolean
  videoOnly?: boolean
}) {
  const { t } = useTranslation()
  const form = useFormContext<ChannelFormValues>()

  return (
    <>
      <FormField
        control={form.control}
        name='base_url'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Video API Base URL *')}</FormLabel>
            <FormControl>
              <Input
                placeholder={t('e.g., https://your-video-api.example.com')}
                disabled={props.sensitiveLocked}
                {...field}
              />
            </FormControl>
            {!props.videoOnly && (
              <FormDescription>
                {props.sharedEndpoint
                  ? t('Base URL for video and material requests.')
                  : t(
                      'Base URL for Seedance video tasks. Materials use this URL when Material Base URL is empty.'
                    )}
              </FormDescription>
            )}
            <FormMessage />
          </FormItem>
        )}
      />
      {!props.sharedEndpoint && !props.videoOnly && (
        <FormField
          control={form.control}
          name='asset_base_url'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Material Base URL')}</FormLabel>
              <FormControl>
                <Input
                  placeholder={t('e.g., https://your-material-api.example.com')}
                  disabled={props.sensitiveLocked}
                  {...field}
                />
              </FormControl>
              <FormDescription>
                {t(
                  'Optional. Used for material library requests; when empty, the video API base URL is used.'
                )}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
      )}
      {!props.hideMaterialRegion && !props.videoOnly && (
        <FormField
          control={form.control}
          name='asset_region'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Unified Material Region')}</FormLabel>
              <FormControl>
                <Input
                  placeholder='cn-beijing'
                  disabled={props.sharedEndpoint && props.sensitiveLocked}
                  {...field}
                />
              </FormControl>
              <FormDescription>
                {t(
                  'Optional. Used for unified material routing and material request signing. Defaults to cn-beijing.'
                )}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
      )}
    </>
  )
}

function VVDanceCredentialFields(props: SeedanceCredentialFieldsProps) {
  const { t } = useTranslation()
  const form = useFormContext<ChannelFormValues>()
  const keepCredentialPlaceholder = t(
    'Leave both fields empty to keep the existing credential'
  )

  return (
    <>
      <FormField
        control={form.control}
        name='key'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('API Key *')}</FormLabel>
            <FormControl>
              <PasswordInput
                autoComplete='new-password'
                placeholder={
                  props.isEditing
                    ? keepCredentialPlaceholder
                    : t('Enter the VVDance API Key')
                }
                {...field}
              />
            </FormControl>
            <FormDescription>
              {t(
                'Used as the Bearer credential for video tasks and for signed asset requests.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='api_secret'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('API Secret *')}</FormLabel>
            <FormControl>
              <PasswordInput
                autoComplete='new-password'
                placeholder={
                  props.isEditing
                    ? keepCredentialPlaceholder
                    : t('Enter the VVDance API Secret')
                }
                {...field}
              />
            </FormControl>
            <FormDescription>
              {t(
                'Used only to sign asset library requests. It is never sent as a video Bearer credential.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='asset_region'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Unified Material Region')}</FormLabel>
            <FormControl>
              <Input placeholder='cn-beijing' {...field} />
            </FormControl>
            <FormDescription>
              {t(
                'Optional. Used for unified material routing and material request signing. Defaults to cn-beijing.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      {props.isEditing && props.canRevealChannelKey && (
        <SavedCredentialReveal
          title={t('Current credential')}
          description={t(
            'Verification required to reveal the saved credential.'
          )}
          placeholder={t('Hidden - verify to reveal')}
          channelKey={props.channelKey}
          isLoading={props.isChannelKeyLoading || props.isVerificationLoading}
          onReveal={props.onRevealKey}
          onCopy={props.onCopyKey}
        />
      )}
    </>
  )
}

function MaterialBackedCredentialFields(props: SeedanceCredentialFieldsProps) {
  const { t } = useTranslation()
  const form = useFormContext<ChannelFormValues>()
  const isBytePlus = props.channelType === SEEDANCE_CHANNEL_TYPES.bytePlusDance
  const keepCredentialPlaceholder = t(
    'Enter new key to update, or leave empty to keep current key'
  )

  return (
    <>
      <FormField
        control={form.control}
        name='material_access_key'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Material AccessKey *')}</FormLabel>
            <FormControl>
              <PasswordInput
                autoComplete='new-password'
                placeholder={
                  props.isEditing
                    ? keepCredentialPlaceholder
                    : t('Enter the material AccessKey')
                }
                {...field}
              />
            </FormControl>
            <FormDescription>
              {t(
                'Used with the material SecretKey to sign material library requests.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='material_secret_key'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Material SecretKey *')}</FormLabel>
            <FormControl>
              <PasswordInput
                autoComplete='new-password'
                placeholder={
                  props.isEditing
                    ? keepCredentialPlaceholder
                    : t('Enter the material SecretKey')
                }
                {...field}
              />
            </FormControl>
            <FormDescription>
              {t(
                'Stored only in the protected channel key and never returned in channel details.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='key'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Video API Key *')}</FormLabel>
            <FormControl>
              <PasswordInput
                autoComplete='new-password'
                placeholder={
                  props.isEditing
                    ? keepCredentialPlaceholder
                    : t(getKeyPromptForType(props.channelType))
                }
                {...field}
              />
            </FormControl>
            <FormDescription>
              {isBytePlus
                ? t('Bearer credential used for Ark video task requests.')
                : t(
                    'Bearer credential used only for encrypted video task requests.'
                  )}
            </FormDescription>
            {props.isEditing && props.canRevealChannelKey && (
              <SavedCredentialReveal
                className='mt-4'
                title={t('Current key')}
                description={t(
                  'Verification required to reveal the saved key.'
                )}
                placeholder={t('Hidden — verify to reveal')}
                channelKey={props.channelKey}
                isLoading={
                  props.isChannelKeyLoading || props.isVerificationLoading
                }
                onReveal={props.onRevealKey}
                onCopy={props.onCopyKey}
              />
            )}
            <FormMessage />
          </FormItem>
        )}
      />
    </>
  )
}

export function SeedanceEndpointFields(props: SeedanceEndpointFieldsProps) {
  if (props.channelType === SEEDANCE_CHANNEL_TYPES.lumlum) {
    return (
      <SeedanceBearerEndpointFields
        sensitiveLocked={props.sensitiveLocked}
        videoOnly
      />
    )
  }
  if (
    props.channelType === SEEDANCE_CHANNEL_TYPES.aiPing ||
    props.channelType === SEEDANCE_CHANNEL_TYPES.mlsvnex
  ) {
    return (
      <SeedanceBearerEndpointFields
        sensitiveLocked={props.sensitiveLocked}
        sharedEndpoint
        hideMaterialRegion={
          props.channelType === SEEDANCE_CHANNEL_TYPES.mlsvnex
        }
      />
    )
  }
  if (props.channelType === SEEDANCE_CHANNEL_TYPES.turboVideo) {
    return <TurboVideoEndpointFields sensitiveLocked={props.sensitiveLocked} />
  }
  if (props.channelType === SEEDANCE_CHANNEL_TYPES.eCloudDance) {
    return <ECloudDanceEndpointFields sensitiveLocked={props.sensitiveLocked} />
  }
  if (props.channelType === SEEDANCE_CHANNEL_TYPES.bytePlusDance) {
    return (
      <BytePlusDanceEndpointFields sensitiveLocked={props.sensitiveLocked} />
    )
  }
  if (
    props.channelType === SEEDANCE_CHANNEL_TYPES.seedanceBearer ||
    props.channelType === SEEDANCE_CHANNEL_TYPES.dxSeedance ||
    props.channelType === SEEDANCE_CHANNEL_TYPES.sophnet
  ) {
    return (
      <SeedanceBearerEndpointFields sensitiveLocked={props.sensitiveLocked} />
    )
  }
  return null
}

export function SeedanceCredentialFields(props: SeedanceCredentialFieldsProps) {
  const config = getSeedanceChannelEditorConfig(props.channelType)
  if (!config?.usesCustomCredentialFields) return null

  if (props.channelType === SEEDANCE_CHANNEL_TYPES.vvDance) {
    return <VVDanceCredentialFields {...props} />
  }
  if (
    props.channelType === SEEDANCE_CHANNEL_TYPES.eCloudDance ||
    props.channelType === SEEDANCE_CHANNEL_TYPES.bytePlusDance
  ) {
    return <MaterialBackedCredentialFields {...props} />
  }
  return null
}
