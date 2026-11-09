import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import type {
  AuthorizationEvent,
  ClientResult,
  Interaction,
  OAuthClient,
  Page,
  ProviderStatus,
} from './types'

// 仅使用主站统一请求实例；协议令牌从不进入浏览器的主站认证状态。
async function get<T>(path: string, params?: Record<string, string | number>) {
  const response = await api.get<{
    success: boolean
    message: string
    data: T
  }>(`/api/sso/${path}`, { params })
  return requireServerSuccess(response.data).data
}
async function write<T>(
  method: 'post' | 'put',
  path: string,
  data: unknown,
  key?: string,
  proof?: string
) {
  const response = await api[method]<{
    success: boolean
    message: string
    data: T
  }>(`/api/sso/${path}`, JSON.stringify(data), {
    headers: {
      'Content-Type': 'application/json',
      ...(key ? { 'Idempotency-Key': key } : {}),
      ...(proof ? { 'X-Security-Proof': proof } : {}),
    },
    singleUseAuthorization: true,
  })
  return requireServerSuccess(response.data).data
}
export const oauthAppsApi = {
  status: () => get<ProviderStatus>('admin/status'),
  clients: (page: number) => get<Page<OAuthClient>>('admin/clients', { page }),
  save: async (
    client: OAuthClient | null,
    data: unknown,
    key: string,
    proof: string
  ): Promise<ClientResult | OAuthClient> => {
    if (client) {
      return write<OAuthClient>(
        'put',
        `admin/clients/${client.client_id}`,
        data,
        undefined,
        proof
      )
    }
    return write<ClientResult>('post', 'admin/clients', data, key, proof)
  },
  rotate: (id: string, key: string, proof: string) =>
    write<ClientResult>('post', `admin/clients/${id}/secret`, {}, key, proof),
  events: (params: Record<string, string | number>) =>
    get<Page<AuthorizationEvent>>('admin/events', params),
  interaction: (request: string) =>
    get<Interaction>(`interaction/${encodeURIComponent(request)}`),
  decide: (request: string, allow: boolean, csrfToken: string) =>
    write<{ redirect_uri: string }>(
      'post',
      `interaction/${encodeURIComponent(request)}`,
      { allow, csrf_token: csrfToken }
    ),
}
