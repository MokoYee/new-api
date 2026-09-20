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
import { create } from 'zustand'
import { persist } from 'zustand/middleware'

import {
  DEFAULT_SYSTEM_NAME,
  DEFAULT_LOGO,
  sanitizeLogoUrl,
  sanitizeSystemName,
} from '@/lib/constants'

export type CurrencyDisplayType = 'USD' | 'CNY' | 'TOKENS' | 'CUSTOM'

export interface CurrencyConfig {
  /** Whether to render quota values as currency instead of raw units */
  displayInCurrency: boolean
  /** Currency presentation strategy configured by the admin */
  quotaDisplayType: CurrencyDisplayType
  /** Number of quota units that equal one USD */
  quotaPerUnit: number
  /** Exchange rate from USD to the configured local currency */
  usdExchangeRate: number
  /** Custom currency symbol configured by the admin (used when type === CUSTOM) */
  customCurrencySymbol: string
  /** Exchange rate from USD to the custom currency (used when type === CUSTOM) */
  customCurrencyExchangeRate: number
}

export interface CustomerServiceChannelConfig {
  qrCodeUrl: string
  label: string
  contactUrl: string
}

export interface CustomerServiceConfig {
  enabled: boolean
  workTime: string
  telegram: CustomerServiceChannelConfig
  whatsapp: CustomerServiceChannelConfig
}

export interface SystemConfig {
  systemName: string
  logo: string
  footerHtml?: string
  demoSiteEnabled?: boolean
  displayTokenStatEnabled?: boolean
  currency: CurrencyConfig
  customerService: CustomerServiceConfig
}

export const DEFAULT_CURRENCY_CONFIG: CurrencyConfig = {
  displayInCurrency: true,
  quotaDisplayType: 'USD',
  quotaPerUnit: 500000,
  usdExchangeRate: 1,
  customCurrencySymbol: '¤',
  customCurrencyExchangeRate: 1,
}

export const DEFAULT_CUSTOMER_SERVICE_CONFIG: CustomerServiceConfig = {
  enabled: false,
  workTime: '',
  telegram: {
    qrCodeUrl: '',
    label: '',
    contactUrl: '',
  },
  whatsapp: {
    qrCodeUrl: '',
    label: '',
    contactUrl: '',
  },
}

interface SystemConfigState {
  config: SystemConfig
  loading: boolean
  brandingResolved: boolean
  loadedLogoUrl: string
  setConfig: (config: Partial<SystemConfig>) => void
  setBrandingResolved: (resolved: boolean) => void
  setLoadedLogoUrl: (url: string) => void
  setLoading: (loading: boolean) => void
}

/**
 * System configuration store with automatic persistence
 * Manages system name, logo, footer HTML and loading states
 */
export const useSystemConfigStore = create<SystemConfigState>()(
  persist(
    (set) => ({
      config: {
        systemName: DEFAULT_SYSTEM_NAME,
        logo: DEFAULT_LOGO,
        currency: { ...DEFAULT_CURRENCY_CONFIG },
        customerService: { ...DEFAULT_CUSTOMER_SERVICE_CONFIG },
      },
      loading: true,
      brandingResolved: false,
      loadedLogoUrl: DEFAULT_LOGO,
      setConfig: (newConfig) =>
        set((state) => {
          const currentCustomerService =
            state.config.customerService ?? DEFAULT_CUSTOMER_SERVICE_CONFIG
          const systemName =
            newConfig.systemName === undefined
              ? state.config.systemName
              : sanitizeSystemName(newConfig.systemName)
          const logo =
            newConfig.logo === undefined
              ? state.config.logo
              : sanitizeLogoUrl(newConfig.logo)
          return {
            config: {
              ...state.config,
              ...newConfig,
              systemName,
              logo,
              currency: {
                ...state.config.currency,
                ...(newConfig.currency ?? {}),
              },
              customerService: {
                ...currentCustomerService,
                ...(newConfig.customerService ?? {}),
                telegram: {
                  ...currentCustomerService.telegram,
                  ...(newConfig.customerService?.telegram ?? {}),
                },
                whatsapp: {
                  ...currentCustomerService.whatsapp,
                  ...(newConfig.customerService?.whatsapp ?? {}),
                },
              },
            },
          }
        }),
      setBrandingResolved: (resolved) => set({ brandingResolved: resolved }),
      setLoadedLogoUrl: (url) => set({ loadedLogoUrl: sanitizeLogoUrl(url) }),
      setLoading: (loading) => set({ loading }),
    }),
    {
      name: 'system-config-storage',
      partialize: (state) => ({
        config: state.config,
        loadedLogoUrl: state.loadedLogoUrl,
      }),
      version: 1,
      migrate: (persistedState) => {
        const persisted = persistedState as {
          config?: SystemConfig
          loadedLogoUrl?: string
        }
        const config = persisted.config ?? {
          systemName: DEFAULT_SYSTEM_NAME,
          logo: DEFAULT_LOGO,
          currency: { ...DEFAULT_CURRENCY_CONFIG },
          customerService: { ...DEFAULT_CUSTOMER_SERVICE_CONFIG },
        }
        return {
          config: {
            ...config,
            systemName: sanitizeSystemName(config.systemName),
            logo: sanitizeLogoUrl(config.logo),
          },
          loadedLogoUrl: sanitizeLogoUrl(persisted.loadedLogoUrl),
        }
      },
    }
  )
)

// Selector helpers for convenience
export const getSystemName = () =>
  useSystemConfigStore.getState().config.systemName

export const getLogo = () => useSystemConfigStore.getState().config.logo

export const getFooterHtml = () =>
  useSystemConfigStore.getState().config.footerHtml
