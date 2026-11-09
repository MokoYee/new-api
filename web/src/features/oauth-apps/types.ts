export interface OAuthClient {
  client_id: string
  name: string
  description: string
  homepage: string
  logo_url: string
  redirect_uris: string[]
  scopes: string[]
  enabled: boolean
  revision: number
  created_at: number
}
export interface AuthorizationEvent {
  id: number
  client_id: string
  client_name: string
  user_id: number
  username: string
  action: string
  ip: string
  user_agent: string
  created_at: number
}
export interface Page<T> {
  items: T[]
  total: number
  page: number
  page_size: number
}
export interface ClientResult {
  client: OAuthClient
  client_secret: string
  replayed?: boolean
}
export interface ProviderStatus {
  ready: boolean
  message?: string
  issuer?: string
  discovery_url?: string
}
export interface Interaction {
  client: OAuthClient
  username: string
  system_name: string
  scope: string[]
  csrf_token: string
  expires_at: number
}
