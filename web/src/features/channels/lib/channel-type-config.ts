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
import {
  CHANNEL_TYPES,
  CHANNEL_TYPE_VLLM,
  CHANNEL_TYPE_SGLANG,
} from '../constants'

// ============================================================================
// Channel Type Configuration
// ============================================================================

export interface ChannelTypeConfig {
  id: number
  name: string
  icon: string
  requiresOrganization?: boolean
  requiresRegion?: boolean
  supportedModels?: string[]
  defaultBaseUrl?: string
  hints?: {
    baseUrl?: string
    key?: string
    models?: string
    other?: string
  }
  validation?: {
    keyFormat?: RegExp
    keyMinLength?: number
  }
}

/**
 * Configuration for each channel type
 */
export const CHANNEL_TYPE_CONFIGS: Record<number, ChannelTypeConfig> = {
  [CHANNEL_TYPE_SGLANG]: {
    id: CHANNEL_TYPE_SGLANG,
    name: CHANNEL_TYPES[CHANNEL_TYPE_SGLANG],
    icon: 'SGLang',
    hints: {
      baseUrl: 'SGLang server address, without /v1',
      key: 'SGLang API key, or EMPTY if authentication is disabled',
      models: 'Models fetched from upstream /v1/models',
    },
  },
  [CHANNEL_TYPE_VLLM]: {
    id: CHANNEL_TYPE_VLLM,
    name: CHANNEL_TYPES[CHANNEL_TYPE_VLLM],
    icon: 'Vllm',
    hints: {
      baseUrl: 'vLLM server address, without /v1',
      key: 'vLLM API key, or EMPTY if authentication is disabled',
      models: 'Models fetched from upstream /v1/models',
    },
  },
  1: {
    id: 1,
    name: CHANNEL_TYPES[1],
    icon: 'openai',
    requiresOrganization: true,
    hints: {
      key: 'Format: sk-...',
      models: 'gpt-4,gpt-4-turbo,gpt-3.5-turbo',
    },
    validation: {
      keyFormat: /^sk-/,
      keyMinLength: 20,
    },
  },
  3: {
    id: 3,
    name: CHANNEL_TYPES[3],
    icon: 'azure',
    requiresRegion: true,
    hints: {
      baseUrl: 'Azure OpenAI Endpoint',
      key: 'Azure API Key',
      models: 'Deployment names',
    },
  },
  14: {
    id: 14,
    name: CHANNEL_TYPES[14],
    icon: 'anthropic',
    hints: {
      key: 'Format: sk-ant-...',
      models: 'claude-3-opus,claude-3-sonnet,claude-3-haiku',
    },
  },
  24: {
    id: 24,
    name: CHANNEL_TYPES[24],
    icon: 'google',
    hints: {
      key: 'Google API Key',
      models: 'gemini-pro,gemini-pro-vision',
    },
  },
  41: {
    id: 41,
    name: CHANNEL_TYPES[41],
    icon: 'google',
    requiresRegion: true,
    hints: {
      key: 'Service account JSON or API key',
      models: 'gemini-pro,gemini-1.5-pro',
      other: 'Region config: {"default": "us-central1"}',
    },
  },
  43: {
    id: 43,
    name: CHANNEL_TYPES[43],
    icon: 'deepseek',
    hints: {
      key: 'DeepSeek API Key',
      models: 'deepseek-chat,deepseek-coder',
    },
  },
  20: {
    id: 20,
    name: CHANNEL_TYPES[20],
    icon: 'openrouter',
    hints: {
      key: 'OpenRouter API Key',
      models: 'Use model IDs from OpenRouter',
    },
  },
  56: {
    id: 56,
    name: CHANNEL_TYPES[56],
    icon: 'replicate',
    hints: {
      key: 'Replicate API Token',
      models: 'Replicate model IDs',
    },
  },
  58: {
    id: 58,
    name: CHANNEL_TYPES[58],
    icon: 'newapi',
    hints: {
      baseUrl: 'Fallback base URL',
      key: 'Used by route auth templates',
      models: 'Models exposed by this channel',
    },
  },
  59: {
    id: 59,
    name: CHANNEL_TYPES[59],
    icon: 'Sub2API',
    hints: {
      baseUrl: 'Sub2API gateway base URL',
      key: 'Sub2API API Key',
      models: 'Models fetched from upstream /v1/models',
    },
  },
  60: {
    id: 60,
    name: CHANNEL_TYPES[60],
    icon: 'NewAPI',
    hints: {
      baseUrl: 'Base URL is required for this channel type',
      key: 'Enter API key for this channel',
      models: 'Models',
    },
  },
  10001: {
    id: 10001,
    name: CHANNEL_TYPES[10001],
    icon: 'openai',
    hints: {
      baseUrl: 'Upstream base URL, e.g. https://token.genvia.ai',
      key: 'Upstream API key',
      models: 'dreamina-seedance-2-0-260128',
    },
  },
  1004: {
    id: 1004,
    name: CHANNEL_TYPES[1004],
    icon: 'Tripo',
    defaultBaseUrl: 'https://openapi.tripo3d.com',
    supportedModels: [
      'v3.1-20260211',
      'v3.0-20250812',
      'v2.5-20250123',
      'P1-20260311',
      'P2-20260801',
      'tripo-splat',
    ],
    hints: { baseUrl: 'Base URL', key: 'Upstream API key', models: 'Models' },
  },
  1003: {
    id: 1003,
    name: CHANNEL_TYPES[1003],
    icon: 'Volcengine',
    defaultBaseUrl: 'https://openspeech.bytedance.com',
    hints: {
      baseUrl: 'Default: https://openspeech.bytedance.com',
      key: 'Volcengine API Key',
      models: 'seed-audio-1.0',
    },
  },
  10020: {
    id: 10020,
    name: CHANNEL_TYPES[10020],
    icon: 'openai',
    hints: {
      baseUrl: 'Base URL',
      key: 'Turbo API key',
      models: 'Video model IDs exposed by this channel',
    },
  },
  10021: {
    id: 10021,
    name: CHANNEL_TYPES[10021],
    icon: 'openai',
    hints: {
      baseUrl: 'VVDance API Base URL',
      key: 'VVDance API Key',
      models: 'Seedance model IDs exposed by this channel',
    },
  },
  10022: {
    id: 10022,
    name: CHANNEL_TYPES[10022],
    icon: 'openai',
    hints: {
      baseUrl: 'ECloudDance video API base URL',
      key: 'ECloudDance video API key and material credentials',
      models: 'Seedance model IDs exposed by this channel',
    },
  },
  10023: {
    id: 10023,
    name: CHANNEL_TYPES[10023],
    icon: 'openai',
    defaultBaseUrl: 'https://ark.ap-southeast.bytepluses.com/api/v3',
    hints: {
      baseUrl: 'Ark video API base URL',
      key: 'Ark video API key and material credentials',
      models: 'Seedance model IDs mapped to Ark ep- endpoint IDs',
    },
  },
  10025: {
    id: 10025,
    name: CHANNEL_TYPES[10025],
    icon: 'doubao',
    hints: {
      baseUrl: 'Base URL',
      key: 'API Key *',
      models: 'Seedance model IDs exposed by this channel',
    },
  },
  10026: {
    id: 10026,
    name: CHANNEL_TYPES[10026],
    icon: 'doubao',
    hints: {
      baseUrl: 'Base URL',
      key: 'API Key *',
      models: 'Seedance model IDs exposed by this channel',
    },
  },
  10027: {
    id: 10027,
    name: CHANNEL_TYPES[10027],
    icon: 'doubao',
    hints: {
      baseUrl: 'Base URL',
      key: 'API Key *',
      models: 'Seedance model IDs exposed by this channel',
    },
  },
  10028: {
    id: 10028,
    name: CHANNEL_TYPES[10028],
    icon: 'doubao',
    hints: {
      baseUrl: 'Base URL',
      key: 'API Key *',
      models: 'Seedance model IDs exposed by this channel',
    },
  },
  10029: {
    id: 10029,
    name: CHANNEL_TYPES[10029],
    icon: 'doubao',
    hints: {
      baseUrl: 'Base URL',
      key: 'API Key *',
      models: 'Seedance model IDs exposed by this channel',
    },
  },
  10030: {
    id: 10030,
    name: CHANNEL_TYPES[10030],
    icon: 'doubao',
    hints: {
      baseUrl: 'Base URL',
      key: 'API Key *',
      models: 'Seedance model IDs exposed by this channel',
    },
  },
}

/**
 * Get configuration for a channel type
 */
export function getChannelTypeConfig(type: number): ChannelTypeConfig {
  return (
    CHANNEL_TYPE_CONFIGS[type] || {
      id: type,
      name: CHANNEL_TYPES[type as keyof typeof CHANNEL_TYPES] || 'Unknown',
      icon: 'openai',
    }
  )
}

export function getDefaultBaseUrl(type: number): string {
  return CHANNEL_TYPE_CONFIGS[type]?.defaultBaseUrl || ''
}

/**
 * Check if channel type requires organization field
 */
export function requiresOrganization(type: number): boolean {
  return CHANNEL_TYPE_CONFIGS[type]?.requiresOrganization || false
}

/**
 * Check if channel type requires region configuration
 */
export function requiresRegion(type: number): boolean {
  return CHANNEL_TYPE_CONFIGS[type]?.requiresRegion || false
}

/**
 * Get hints for channel type
 */
export function getChannelTypeHints(type: number) {
  return CHANNEL_TYPE_CONFIGS[type]?.hints || {}
}

/**
 * Validate API key format for channel type
 */
export function validateKeyFormat(type: number, key: string): boolean {
  const config = CHANNEL_TYPE_CONFIGS[type]
  if (!config?.validation) return true

  const { keyFormat, keyMinLength } = config.validation

  if (keyMinLength && key.length < keyMinLength) {
    return false
  }

  if (keyFormat && !keyFormat.test(key)) {
    return false
  }

  return true
}
