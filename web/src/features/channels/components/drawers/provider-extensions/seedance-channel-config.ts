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
export const SEEDANCE_CHANNEL_TYPES = {
  turboVideo: 10020,
  vvDance: 10021,
  eCloudDance: 10022,
  bytePlusDance: 10023,
  seedanceBearer: 10025,
  aiPing: 10026,
  dxSeedance: 10027,
  sophnet: 10028,
  mlsvnex: 10029,
  lumlum: 10030,
} as const

type SeedanceChannelEditorConfig = {
  supportsMultiKeyAddMode: boolean
  usesCompositeCredential: boolean
  requiresApiSecret: boolean
  requiresMaterialCredential: boolean
  requiresAssetBaseUrl: boolean
  requiresAssetRegion: boolean
  requiresAssetProjectName: boolean
  requiresAssetPoolId: boolean
  usesCustomEndpointFields: boolean
  usesCustomCredentialFields: boolean
  keepsAssetFieldsEditableWhenSensitiveLocked: boolean
  hidesAddMode: boolean
}

const SEEDANCE_CHANNEL_EDITOR_CONFIGS: Record<
  number,
  SeedanceChannelEditorConfig
> = {
  [SEEDANCE_CHANNEL_TYPES.lumlum]: {
    supportsMultiKeyAddMode: false,
    usesCompositeCredential: false,
    requiresApiSecret: false,
    requiresMaterialCredential: false,
    requiresAssetBaseUrl: false,
    requiresAssetRegion: false,
    requiresAssetProjectName: false,
    requiresAssetPoolId: false,
    usesCustomEndpointFields: true,
    usesCustomCredentialFields: false,
    keepsAssetFieldsEditableWhenSensitiveLocked: false,
    hidesAddMode: true,
  },
  [SEEDANCE_CHANNEL_TYPES.aiPing]: {
    supportsMultiKeyAddMode: false,
    usesCompositeCredential: false,
    requiresApiSecret: false,
    requiresMaterialCredential: false,
    requiresAssetBaseUrl: false,
    requiresAssetRegion: false,
    requiresAssetProjectName: false,
    requiresAssetPoolId: false,
    usesCustomEndpointFields: true,
    usesCustomCredentialFields: false,
    keepsAssetFieldsEditableWhenSensitiveLocked: false,
    hidesAddMode: true,
  },
  [SEEDANCE_CHANNEL_TYPES.turboVideo]: {
    supportsMultiKeyAddMode: true,
    usesCompositeCredential: false,
    requiresApiSecret: false,
    requiresMaterialCredential: false,
    requiresAssetBaseUrl: true,
    requiresAssetRegion: false,
    requiresAssetProjectName: false,
    requiresAssetPoolId: false,
    usesCustomEndpointFields: true,
    usesCustomCredentialFields: false,
    keepsAssetFieldsEditableWhenSensitiveLocked: true,
    hidesAddMode: false,
  },
  [SEEDANCE_CHANNEL_TYPES.vvDance]: {
    supportsMultiKeyAddMode: false,
    usesCompositeCredential: true,
    requiresApiSecret: true,
    requiresMaterialCredential: false,
    requiresAssetBaseUrl: false,
    requiresAssetRegion: false,
    requiresAssetProjectName: false,
    requiresAssetPoolId: false,
    usesCustomEndpointFields: false,
    usesCustomCredentialFields: true,
    keepsAssetFieldsEditableWhenSensitiveLocked: false,
    hidesAddMode: true,
  },
  [SEEDANCE_CHANNEL_TYPES.eCloudDance]: {
    supportsMultiKeyAddMode: false,
    usesCompositeCredential: true,
    requiresApiSecret: false,
    requiresMaterialCredential: true,
    requiresAssetBaseUrl: true,
    requiresAssetRegion: false,
    requiresAssetProjectName: false,
    requiresAssetPoolId: true,
    usesCustomEndpointFields: true,
    usesCustomCredentialFields: true,
    keepsAssetFieldsEditableWhenSensitiveLocked: false,
    hidesAddMode: false,
  },
  [SEEDANCE_CHANNEL_TYPES.bytePlusDance]: {
    supportsMultiKeyAddMode: false,
    usesCompositeCredential: true,
    requiresApiSecret: false,
    requiresMaterialCredential: true,
    requiresAssetBaseUrl: true,
    requiresAssetRegion: true,
    requiresAssetProjectName: true,
    requiresAssetPoolId: false,
    usesCustomEndpointFields: true,
    usesCustomCredentialFields: true,
    keepsAssetFieldsEditableWhenSensitiveLocked: false,
    hidesAddMode: true,
  },
  [SEEDANCE_CHANNEL_TYPES.seedanceBearer]: {
    supportsMultiKeyAddMode: false,
    usesCompositeCredential: false,
    requiresApiSecret: false,
    requiresMaterialCredential: false,
    requiresAssetBaseUrl: false,
    requiresAssetRegion: false,
    requiresAssetProjectName: false,
    requiresAssetPoolId: false,
    usesCustomEndpointFields: true,
    usesCustomCredentialFields: false,
    keepsAssetFieldsEditableWhenSensitiveLocked: false,
    hidesAddMode: true,
  },
  [SEEDANCE_CHANNEL_TYPES.dxSeedance]: {
    supportsMultiKeyAddMode: false,
    usesCompositeCredential: false,
    requiresApiSecret: false,
    requiresMaterialCredential: false,
    requiresAssetBaseUrl: false,
    requiresAssetRegion: false,
    requiresAssetProjectName: false,
    requiresAssetPoolId: false,
    usesCustomEndpointFields: true,
    usesCustomCredentialFields: false,
    keepsAssetFieldsEditableWhenSensitiveLocked: false,
    hidesAddMode: true,
  },
  [SEEDANCE_CHANNEL_TYPES.sophnet]: {
    supportsMultiKeyAddMode: false,
    usesCompositeCredential: false,
    requiresApiSecret: false,
    requiresMaterialCredential: false,
    requiresAssetBaseUrl: false,
    requiresAssetRegion: false,
    requiresAssetProjectName: false,
    requiresAssetPoolId: false,
    usesCustomEndpointFields: true,
    usesCustomCredentialFields: false,
    keepsAssetFieldsEditableWhenSensitiveLocked: false,
    hidesAddMode: true,
  },
  [SEEDANCE_CHANNEL_TYPES.mlsvnex]: {
    supportsMultiKeyAddMode: false,
    usesCompositeCredential: false,
    requiresApiSecret: false,
    requiresMaterialCredential: false,
    requiresAssetBaseUrl: false,
    requiresAssetRegion: false,
    requiresAssetProjectName: false,
    requiresAssetPoolId: false,
    usesCustomEndpointFields: true,
    usesCustomCredentialFields: false,
    keepsAssetFieldsEditableWhenSensitiveLocked: false,
    hidesAddMode: true,
  },
}

export function getSeedanceChannelEditorConfig(
  channelType: number | undefined
): SeedanceChannelEditorConfig | undefined {
  if (channelType === undefined) return undefined
  return SEEDANCE_CHANNEL_EDITOR_CONFIGS[channelType]
}
