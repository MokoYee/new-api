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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { afterEach, expect, it, vi } from 'vitest'

import type { ModelPricingConfig } from '@/features/model-pricing/api'
import { pricingOptions } from '@/features/model-pricing/pricing'
import { SettingsPageProvider } from '@/features/system-settings/components/settings-page-context'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { RatioSettingsCard } from '../ratio-settings-card'

const wanExpression =
  'param("resolution") == "480p" ? tier("480p", fixed(param("duration") * 0.04411764705882353)) : param("resolution") == "720p" ? tier("720p", fixed(param("duration") * 0.08823529411764706)) : tier("1080p", fixed(param("duration") * 0.17647058823529413))'
const modelDefaults = {
  ModelPrice: '{"seedance-test":0.1}',
  ModelRatio: '{}',
  CompletionRatio: '{}',
  CacheRatio: '{}',
  CreateCacheRatio: '{}',
  ImageRatio: '{}',
  AudioRatio: '{}',
  AudioCompletionRatio: '{}',
  BillingMode: '{"wan3.0-video":"tiered_expr"}',
  BillingExpr: JSON.stringify({ 'wan3.0-video': wanExpression }),
  PluginBillingExpr: '{}',
  ExposeRatioEnabled: false,
}
const previousUser = useAuthStore.getState().auth.user
let client: QueryClient

function Fixture() {
  const [actionsContainer, setActionsContainer] =
    useState<HTMLDivElement | null>(null)
  return (
    <QueryClientProvider client={client}>
      <header>
        <div ref={setActionsContainer} />
      </header>
      <SettingsPageProvider actionsContainer={actionsContainer}>
        <RatioSettingsCard
          modelDefaults={modelDefaults}
          groupDefaults={{
            GroupRatio: '{}',
            TopupGroupRatio: '{}',
            UserUsableGroups: '{}',
            GroupGroupRatio: '{}',
            AutoGroups: '[]',
            MaxTokenAutoGroups: 3,
            DefaultUseAutoGroup: false,
            GroupSpecialUsableGroup: '{}',
          }}
          toolPricesDefault='{}'
          visibleTabs={['models']}
        />
      </SettingsPageProvider>
    </QueryClientProvider>
  )
}

function setup() {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const snapshot: ModelPricingConfig = {
    empty_version: 'empty',
    options: pricingOptions(modelDefaults),
    entries: [
      {
        model_name: 'seedance-test',
        version: 'seedance-v1',
        configured: { ModelPrice: 0.1 },
        effective: { ModelPrice: 0.1 },
      },
      {
        model_name: 'wan3.0-video',
        version: 'wan-v1',
        configured: {
          'billing_setting.billing_mode': 'tiered_expr',
          'billing_setting.billing_expr': wanExpression,
        },
        effective: {
          'billing_setting.billing_mode': 'tiered_expr',
          'billing_setting.billing_expr': wanExpression,
        },
      },
    ],
  }
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url === '/api/option/model_pricing' ? snapshot : [],
      vendors: [],
    },
  }))
  const patch = vi
    .spyOn(api, 'patch')
    .mockResolvedValue({ data: { success: true } })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(<Fixture />)
  return { patch, put }
}

function getSaveButton() {
  const buttons = screen.getAllByRole('button', { name: 'Save model prices' })
  return (
    buttons.find((button) => !button.closest('form')) ?? buttons[0]
  )
}

async function confirmPriceChanges() {
  const dialog = await screen.findByRole('alertdialog', {
    name: 'Confirm price changes',
  })
  fireEvent.click(
    within(dialog).getByRole('button', { name: 'Confirm and save' })
  )
}

afterEach(() => {
  client?.clear()
  useAuthStore.getState().auth.setUser(previousUser)
})

it('saves only the edited model without submitting unrelated legacy Wan pricing', async () => {
  const { patch, put } = setup()
  const user = userEvent.setup()
  await waitFor(() => expect(client.isFetching()).toBe(0))
  const row = (await screen.findByText('seedance-test')).closest('tr')
  if (!row) throw new Error('Pricing row is missing')
  await user.click(within(row).getByRole('button', { name: 'Edit' }))
  await user.click(
    await screen.findByRole('tab', { name: 'Per-request (deprecated)' })
  )
  fireEvent.change(screen.getByRole('textbox', { name: 'Fixed price' }), {
    target: { value: '0.25' },
  })
  await user.click(getSaveButton())
  await confirmPriceChanges()
  await waitFor(() =>
    expect(patch).toHaveBeenCalledWith('/api/option/model_pricing', {
      changes: [
        {
          model_name: 'seedance-test',
          expected_version: 'seedance-v1',
          pricing: {
            ModelPrice: 0.25,
            'billing_setting.billing_mode': 'ratio',
          },
        },
      ],
    })
  )
  expect(put).not.toHaveBeenCalled()
})

it('does not submit any pricing when saving unchanged configuration', async () => {
  const { patch, put } = setup()
  const user = userEvent.setup()
  await screen.findByText('seedance-test')
  await user.click(screen.getByRole('button', { name: 'Switch to JSON' }))
  await user.click(getSaveButton())
  expect(patch).not.toHaveBeenCalled()
  expect(put).not.toHaveBeenCalled()
})

it('updates only visibility when toggling the ratio API without price changes', async () => {
  const { patch, put } = setup()
  const user = userEvent.setup()
  await screen.findByText('seedance-test')
  await user.click(screen.getByRole('switch', { name: 'Expose ratio API' }))
  await user.click(screen.getByRole('button', { name: 'Switch to JSON' }))
  await user.click(getSaveButton())
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith('/api/option/', {
      key: 'ExposeRatioEnabled',
      value: true,
    })
  )
  expect(patch).not.toHaveBeenCalled()
})

it('keeps the edit after a version conflict and offers an explicit reload', async () => {
  const { patch, put } = setup()
  patch.mockRejectedValueOnce(
    new Error('model pricing changed; reload before saving')
  )
  const user = userEvent.setup()
  await waitFor(() => expect(client.isFetching()).toBe(0))
  const row = (await screen.findByText('seedance-test')).closest('tr')
  if (!row) throw new Error('Pricing row is missing')
  await user.click(within(row).getByRole('button', { name: 'Edit' }))
  await user.click(
    await screen.findByRole('tab', { name: 'Per-request (deprecated)' })
  )
  fireEvent.change(screen.getByRole('textbox', { name: 'Fixed price' }), {
    target: { value: '0.25' },
  })
  await user.click(getSaveButton())
  await confirmPriceChanges()
  expect(
    await screen.findByRole('button', { name: 'Reload pricing' })
  ).toBeVisible()
  expect(screen.getByRole('textbox', { name: 'Fixed price' })).toHaveValue(
    '0.25'
  )
  expect(put).not.toHaveBeenCalled()
})
