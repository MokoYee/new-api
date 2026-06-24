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
import * as z from 'zod'
import type { ReactNode } from 'react'
import type { Resolver } from 'react-hook-form'
import { zodResolver } from '@hookform/resolvers/zod'
import { useTranslation } from 'react-i18next'
import { IconTelegram, IconWhatsapp } from '@/assets/brand-icons'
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
import { FormDirtyIndicator } from '../components/form-dirty-indicator'
import { FormNavigationGuard } from '../components/form-navigation-guard'
import {
  SettingsControlGroup,
  SettingsForm,
  SettingsFormGrid,
  SettingsFormGridItem,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useSettingsForm } from '../hooks/use-settings-form'
import { useUpdateOption } from '../hooks/use-update-option'

const customerServiceSchemaBase = z.object({
  CustomerServiceEnabled: z.boolean(),
  CustomerServiceWorkTime: z.string(),
  CustomerServiceTelegramQRCodeURL: z.string(),
  CustomerServiceTelegramAccount: z.string(),
  CustomerServiceTelegramContactURL: z.string(),
  CustomerServiceWhatsAppQRCodeURL: z.string(),
  CustomerServiceWhatsAppPhone: z.string(),
  CustomerServiceWhatsAppContactURL: z.string(),
})

type CustomerServiceFormValues = z.infer<typeof customerServiceSchemaBase>

type CustomerServiceSectionProps = {
  defaultValues: CustomerServiceFormValues
}

function normalizeValue(value: unknown): string {
  if (value === undefined || value === null) return ''
  return typeof value === 'string' ? value : String(value)
}

function ChannelHeader(props: {
  icon: ReactNode
  title: string
  description: string
}) {
  return (
    <div className='flex min-w-0 items-center gap-2'>
      <div className='bg-muted text-primary flex size-8 shrink-0 items-center justify-center rounded-lg'>
        {props.icon}
      </div>
      <div className='min-w-0'>
        <h3 className='text-sm font-medium'>{props.title}</h3>
        <p className='text-muted-foreground text-xs'>{props.description}</p>
      </div>
    </div>
  )
}

export function CustomerServiceSection({
  defaultValues,
}: CustomerServiceSectionProps) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()

  const httpsUrlSchemaWithI18n = z
    .string()
    .optional()
    .transform((value) => value?.trim() ?? '')
    .refine((value) => value === '' || /^https:\/\/[^/\s]+\S*$/i.test(value), {
      message: t('Please enter a valid HTTPS URL'),
    })

  const customerServiceSchemaWithI18n = z.object({
    CustomerServiceEnabled: z.boolean(),
    CustomerServiceWorkTime: z.string().optional(),
    CustomerServiceTelegramQRCodeURL: httpsUrlSchemaWithI18n,
    CustomerServiceTelegramAccount: z.string().optional(),
    CustomerServiceTelegramContactURL: httpsUrlSchemaWithI18n,
    CustomerServiceWhatsAppQRCodeURL: httpsUrlSchemaWithI18n,
    CustomerServiceWhatsAppPhone: z.string().optional(),
    CustomerServiceWhatsAppContactURL: httpsUrlSchemaWithI18n,
  })

  const normalizedDefaults: CustomerServiceFormValues = {
    CustomerServiceEnabled: Boolean(defaultValues.CustomerServiceEnabled),
    CustomerServiceWorkTime:
      normalizeValue(defaultValues.CustomerServiceWorkTime) || '09:30-23:30',
    CustomerServiceTelegramQRCodeURL: normalizeValue(
      defaultValues.CustomerServiceTelegramQRCodeURL
    ),
    CustomerServiceTelegramAccount: normalizeValue(
      defaultValues.CustomerServiceTelegramAccount
    ),
    CustomerServiceTelegramContactURL: normalizeValue(
      defaultValues.CustomerServiceTelegramContactURL
    ),
    CustomerServiceWhatsAppQRCodeURL: normalizeValue(
      defaultValues.CustomerServiceWhatsAppQRCodeURL
    ),
    CustomerServiceWhatsAppPhone: normalizeValue(
      defaultValues.CustomerServiceWhatsAppPhone
    ),
    CustomerServiceWhatsAppContactURL: normalizeValue(
      defaultValues.CustomerServiceWhatsAppContactURL
    ),
  }

  const { form, handleSubmit, handleReset, isDirty, isSubmitting } =
    useSettingsForm<CustomerServiceFormValues>({
      resolver: zodResolver(customerServiceSchemaWithI18n) as Resolver<
        CustomerServiceFormValues,
        unknown,
        CustomerServiceFormValues
      >,
      defaultValues: normalizedDefaults,
      onSubmit: async (_data, changedFields) => {
        for (const [key, value] of Object.entries(changedFields)) {
          await updateOption.mutateAsync({
            key,
            value:
              typeof value === 'boolean'
                ? String(value)
                : normalizeValue(value).trim(),
          })
        }
      },
    })

  return (
    <>
      <FormNavigationGuard when={isDirty} />

      <SettingsSection title={t('Customer Service')}>
        <Form {...form}>
          <SettingsForm onSubmit={handleSubmit}>
            <SettingsPageFormActions
              onSave={handleSubmit}
              onReset={handleReset}
              isSaving={isSubmitting || updateOption.isPending}
              isResetDisabled={!isDirty}
              saveLabel='Save customer service settings'
            />
            <FormDirtyIndicator isDirty={isDirty} />

            <FormField
              control={form.control}
              name='CustomerServiceEnabled'
              render={({ field }) => (
                <SettingsSwitchItem>
                  <SettingsSwitchContent>
                    <FormLabel>{t('Enable customer service')}</FormLabel>
                    <FormDescription>
                      {t(
                        'Show a floating customer service entry on public and authenticated pages.'
                      )}
                    </FormDescription>
                  </SettingsSwitchContent>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                </SettingsSwitchItem>
              )}
            />

            <FormField
              control={form.control}
              name='CustomerServiceWorkTime'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Service hours')}</FormLabel>
                  <FormControl>
                    <Input placeholder='09:30-23:30' {...field} />
                  </FormControl>
                  <FormDescription>
                    {t('Displayed next to each contact channel.')}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />

            <SettingsControlGroup>
              <ChannelHeader
                icon={<IconTelegram className='size-4' />}
                title='Telegram'
                description={t('Telegram customer service configuration')}
              />
              <SettingsFormGrid>
                <FormField
                  control={form.control}
                  name='CustomerServiceTelegramQRCodeURL'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('QR code image URL')}</FormLabel>
                      <FormControl>
                        <Input
                          placeholder='https://example.com/telegram-qr.png'
                          {...field}
                        />
                      </FormControl>
                      <FormDescription>
                        {t('Only HTTPS image URLs are accepted.')}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />

                <FormField
                  control={form.control}
                  name='CustomerServiceTelegramAccount'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Account name')}</FormLabel>
                      <FormControl>
                        <Input placeholder='ipdeep_service' {...field} />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />

                <SettingsFormGridItem span='full'>
                  <FormField
                    control={form.control}
                    name='CustomerServiceTelegramContactURL'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Contact link')}</FormLabel>
                        <FormControl>
                          <Input
                            placeholder='https://t.me/ipdeep_service'
                            {...field}
                          />
                        </FormControl>
                        <FormDescription>
                          {t('Opened in a new tab from the contact button.')}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                </SettingsFormGridItem>
              </SettingsFormGrid>
            </SettingsControlGroup>

            <SettingsControlGroup>
              <ChannelHeader
                icon={<IconWhatsapp className='size-4 text-emerald-500' />}
                title='WhatsApp'
                description={t('WhatsApp customer service configuration')}
              />
              <SettingsFormGrid>
                <FormField
                  control={form.control}
                  name='CustomerServiceWhatsAppQRCodeURL'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('QR code image URL')}</FormLabel>
                      <FormControl>
                        <Input
                          placeholder='https://example.com/whatsapp-qr.png'
                          {...field}
                        />
                      </FormControl>
                      <FormDescription>
                        {t('Only HTTPS image URLs are accepted.')}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />

                <FormField
                  control={form.control}
                  name='CustomerServiceWhatsAppPhone'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Phone number')}</FormLabel>
                      <FormControl>
                        <Input placeholder='85254636218' {...field} />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />

                <SettingsFormGridItem span='full'>
                  <FormField
                    control={form.control}
                    name='CustomerServiceWhatsAppContactURL'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Contact link')}</FormLabel>
                        <FormControl>
                          <Input
                            placeholder='https://wa.me/85254636218'
                            {...field}
                          />
                        </FormControl>
                        <FormDescription>
                          {t('Opened in a new tab from the contact button.')}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                </SettingsFormGridItem>
              </SettingsFormGrid>
            </SettingsControlGroup>
          </SettingsForm>
        </Form>
      </SettingsSection>
    </>
  )
}
