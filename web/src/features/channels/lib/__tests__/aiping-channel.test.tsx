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
import { fireEvent, render, screen } from '@testing-library/react'
import { useForm } from 'react-hook-form'
import { describe, expect, it } from 'vitest'

import { Form } from '@/components/ui/form'

import { SEEDANCE_CHANNEL_TYPES } from '../../components/drawers/provider-extensions/seedance-channel-config'
import { SeedanceEndpointFields } from '../../components/drawers/provider-extensions/seedance-provider-fields'
import { CHANNEL_TYPE_OPTIONS } from '../../constants'
import {
  buildSettingJSON,
  channelFormSchema,
  CHANNEL_FORM_DEFAULT_VALUES,
  type ChannelFormValues,
} from '../channel-form'

const defaults = {
  ...CHANNEL_FORM_DEFAULT_VALUES,
  type: SEEDANCE_CHANNEL_TYPES.aiPing,
  name: 'AI-Ping',
  key: 'test-key',
  base_url: 'https://provider.example.com/api/v1',
  models: 'Doubao-Seedance-2.0',
}

function Fixture(props: { locked?: boolean }) {
  const form = useForm<ChannelFormValues>({ defaultValues: defaults })
  return (
    <Form {...form}>
      <SeedanceEndpointFields
        channelType={SEEDANCE_CHANNEL_TYPES.aiPing}
        sensitiveLocked={Boolean(props.locked)}
      />
    </Form>
  )
}

describe('AI-Ping channel', () => {
  it('offers AI-Ping and persists only the supported material settings', () => {
    expect(CHANNEL_TYPE_OPTIONS).toContainEqual({
      value: 10026,
      label: 'AI-Ping',
    })
    expect(channelFormSchema.safeParse(defaults).success).toBe(true)
    const setting = JSON.parse(
      buildSettingJSON({
        ...defaults,
        asset_project_name: 'stale-other-provider',
        asset_base_url: 'https://stale.example.com',
      })
    )
    expect(setting.asset_region).toBe('cn-beijing')
    expect(setting).not.toHaveProperty('asset_project_name')
    expect(setting).not.toHaveProperty('asset_base_url')
  })

  it('rejects invalid channel addresses and multiple credentials', () => {
    for (const fields of [
      { base_url: '' },
      { base_url: 'http://provider.example.com' },
      { key: 'one|two' },
      { multi_key_mode: 'batch' },
      { asset_region: 'invalid_region' },
    ]) {
      expect(
        channelFormSchema.safeParse({ ...defaults, ...fields }).success
      ).toBe(false)
    }
  })

  it('edits the shared address without exposing a separate material address', () => {
    render(<Fixture />)
    const input = screen.getByRole('textbox', { name: 'Video API Base URL *' })
    fireEvent.change(input, {
      target: { value: 'https://another.example.com' },
    })
    expect(input).toHaveValue('https://another.example.com')
    expect(
      screen.queryByRole('textbox', { name: 'Material Base URL' })
    ).toBeNull()
    expect(
      screen.getByRole('textbox', { name: 'Unified Material Region' })
    ).toBeEnabled()
  })

  it('disables endpoint configuration without sensitive editing permission', () => {
    render(<Fixture locked />)
    expect(
      screen.getByRole('textbox', { name: 'Video API Base URL *' })
    ).toBeDisabled()
    expect(
      screen.getByRole('textbox', { name: 'Unified Material Region' })
    ).toBeDisabled()
  })
})
