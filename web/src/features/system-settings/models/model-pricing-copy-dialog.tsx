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
import { useEffect, useMemo } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import * as z from 'zod'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'

const COPY_MODEL_PRICING_FORM_ID = 'copy-model-pricing-form'

type ModelPricingCopyDialogProps = {
  open: boolean
  sourceName: string
  existingModelNames: readonly string[]
  onOpenChange: (open: boolean) => void
  onCopy: (name: string) => void
}

export function ModelPricingCopyDialog(props: ModelPricingCopyDialogProps) {
  const { t } = useTranslation()
  const existingModelNames = useMemo(
    () => new Set(props.existingModelNames),
    [props.existingModelNames]
  )
  const schema = useMemo(
    () =>
      z.object({
        name: z
          .string()
          .trim()
          .min(1, t('Model name is required'))
          .refine((name) => !existingModelNames.has(name), {
            message: t('A model with this name already exists.'),
          }),
      }),
    [existingModelNames, t]
  )
  const form = useForm<z.infer<typeof schema>>({
    resolver: zodResolver(schema),
    defaultValues: { name: `${props.sourceName}-copy` },
  })

  useEffect(() => {
    if (props.open) form.reset({ name: `${props.sourceName}-copy` })
  }, [form, props.open, props.sourceName])

  const handleSubmit = (values: z.infer<typeof schema>) => {
    props.onCopy(values.name)
    props.onOpenChange(false)
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Copy {{name}} pricing', { name: props.sourceName })}
      contentClassName='sm:max-w-md'
      contentHeight='auto'
      initialFocus
      footer={
        <>
          <Button
            type='button'
            variant='outline'
            onClick={() => props.onOpenChange(false)}
          >
            {t('Cancel')}
          </Button>
          <Button type='submit' form={COPY_MODEL_PRICING_FORM_ID}>
            {t('Copy')}
          </Button>
        </>
      }
    >
      <Form {...form}>
        <form
          id={COPY_MODEL_PRICING_FORM_ID}
          onSubmit={form.handleSubmit(handleSubmit)}
        >
          <FormField
            control={form.control}
            name='name'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('New model name')}</FormLabel>
                <FormControl>
                  <Input placeholder={t('gpt-4')} {...field} />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
        </form>
      </Form>
    </Dialog>
  )
}
