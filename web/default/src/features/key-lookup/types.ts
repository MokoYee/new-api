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
export type KeyLookupToken = {
  name: string
  key: string
  status: number
  created_time: number
  accessed_time: number
  expired_time: number
  remain_quota: number
  used_quota: number
  total_quota: number
  unlimited_quota: boolean
  model_limits_enabled: boolean
  model_limits: Record<string, boolean>
  current_group_ratio?: number
  has_special_group_ratio: boolean
}

export type KeyLookupLog = {
  created_at: number
  type: number
  model_name: string
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
  cache_tokens: number
  cache_write_tokens: number
  cache_write_5m_tokens: number
  cache_write_1h_tokens: number
  quota: number
  use_time: number
  first_response_time_ms?: number
  is_stream: boolean
  detail: string
  request_path: string
  pricing?: KeyLookupPricing
}

export type KeyLookupPricing = {
  model_ratio?: number
  completion_ratio?: number
  model_price?: number
  input_price?: number
  output_price?: number
}

export type KeyLookupSummary = {
  request_count: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
  cache_tokens: number
  cache_write_tokens: number
  cache_write_5m_tokens: number
  cache_write_1h_tokens: number
  consume_quota: number
  refund_quota: number
  net_quota: number
  latest_accessed_at: number
}

export type KeyLookupData = {
  token: KeyLookupToken
  summary: KeyLookupSummary
  logs: KeyLookupLog[]
}

export type KeyLookupResponse = {
  success: boolean
  message: string
  data?: KeyLookupData
}
