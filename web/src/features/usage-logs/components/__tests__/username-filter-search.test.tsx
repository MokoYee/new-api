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
  afterAll,
  beforeEach,
  describe,
  expect,
  jest,
  mock,
  test,
} from 'bun:test'

import { Window } from 'happy-dom'

const searchCalls: string[] = []
const managedSearchCalls: string[] = []
const usersApi = await import('../../../users/api')

mock.module('../../../users/api', () => ({
  ...usersApi,
  searchUsers: async (params: { keyword: string }) => {
    searchCalls.push(params.keyword)
    return {
      success: true,
      data: {
        items: [
          {
            username: params.keyword,
            display_name: params.keyword,
          },
        ],
      },
    }
  },
  getAgentManagedUsers: async (params: { keyword: string }) => {
    managedSearchCalls.push(params.keyword)
    const username = params.keyword || 'managed-user'
    return {
      success: true,
      data: {
        items: [
          {
            username,
            display_name:
              username === 'managed-user' ? 'Managed User' : username,
          },
        ],
      },
    }
  },
}))

const domWindow = new Window()
const domGlobals = [
  'window',
  'document',
  'navigator',
  'HTMLElement',
  'HTMLButtonElement',
  'HTMLInputElement',
  'SVGElement',
  'Node',
  'Element',
  'Event',
  'CompositionEvent',
  'PointerEvent',
  'CustomEvent',
  'MutationObserver',
  'ResizeObserver',
  'requestAnimationFrame',
  'cancelAnimationFrame',
  'getComputedStyle',
] as const

for (const key of domGlobals) {
  Object.defineProperty(globalThis, key, {
    configurable: true,
    value: domWindow[key],
  })
}

const reactTestGlobals = globalThis as typeof globalThis & {
  IS_REACT_ACT_ENVIRONMENT?: boolean
}
reactTestGlobals.IS_REACT_ACT_ENVIRONMENT = true

const { act } = await import('react')
const { createRoot } = await import('react-dom/client')
const { QueryClient, QueryClientProvider } =
  await import('@tanstack/react-query')
const { createInstance } = await import('i18next')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { LogUsernameFilterCombobox } =
  await import('../log-username-filter-combobox')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: {
    en: {
      translation: {
        Username: 'Username',
        'Search usernames...': 'Search usernames...',
        'No users found': 'No users found',
        'All Users': 'All Users',
      },
    },
  },
})

function changeInputValue(input: HTMLInputElement, value: string) {
  const valueSetter = Object.getOwnPropertyDescriptor(
    domWindow.HTMLInputElement.prototype,
    'value'
  )?.set
  expect(valueSetter).toBeDefined()
  valueSetter?.call(input, value)
  input.dispatchEvent(
    new domWindow.Event('input', { bubbles: true }) as unknown as Event
  )
}

describe('username filter search', () => {
  beforeEach(() => {
    searchCalls.length = 0
    managedSearchCalls.length = 0
    document.body.replaceChildren()
  })

  afterAll(() => {
    jest.useRealTimers()
    domWindow.close()
  })

  test('queries only the final keyword after continuous input settles', async () => {
    jest.useFakeTimers()
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    await act(async () => {
      root.render(
        <QueryClientProvider client={queryClient}>
          <I18nextProvider i18n={i18n}>
            <LogUsernameFilterCombobox onValueChange={() => undefined} />
          </I18nextProvider>
        </QueryClientProvider>
      )
    })

    const trigger = container.querySelector<HTMLButtonElement>(
      'button[role="combobox"]'
    )
    expect(trigger).not.toBeNull()
    await act(async () => trigger?.click())

    const input = document.querySelector<HTMLInputElement>(
      'input[placeholder="Search usernames..."]'
    )
    expect(input).not.toBeNull()

    await act(async () => {
      if (!input) return
      changeInputValue(input, 'j')
      changeInputValue(input, 'ji')
      changeInputValue(input, 'jiyao')
      jest.advanceTimersByTime(399)
    })
    expect(searchCalls).toEqual([])

    await act(async () => {
      jest.advanceTimersByTime(1)
      await Promise.resolve()
    })
    expect(searchCalls).toEqual(['jiyao'])
    expect(document.body.textContent?.includes('jiyao (jiyao)')).toBe(false)

    await act(async () => root.unmount())
    queryClient.clear()
    jest.useRealTimers()
  })

  test('waits for input method composition to finish before querying', async () => {
    jest.useFakeTimers()
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    await act(async () => {
      root.render(
        <QueryClientProvider client={queryClient}>
          <I18nextProvider i18n={i18n}>
            <LogUsernameFilterCombobox onValueChange={() => undefined} />
          </I18nextProvider>
        </QueryClientProvider>
      )
    })

    const trigger = container.querySelector<HTMLButtonElement>(
      'button[role="combobox"]'
    )
    await act(async () => trigger?.click())
    const input = document.querySelector<HTMLInputElement>(
      'input[placeholder="Search usernames..."]'
    )
    expect(input).not.toBeNull()

    await act(async () => {
      if (!input) return
      input.dispatchEvent(
        new domWindow.CompositionEvent('compositionstart', {
          bubbles: true,
        }) as unknown as Event
      )
      changeInputValue(input, 'ji')
      changeInputValue(input, 'jiyao')
      jest.advanceTimersByTime(800)
    })
    expect(searchCalls).toEqual([])

    await act(async () => {
      if (!input) return
      changeInputValue(input, '嘉瑶')
      input.dispatchEvent(
        new domWindow.CompositionEvent('compositionend', {
          bubbles: true,
        }) as unknown as Event
      )
    })
    await act(async () => {
      jest.advanceTimersByTime(400)
      await Promise.resolve()
    })
    expect(searchCalls).toEqual(['嘉瑶'])

    await act(async () => root.unmount())
    queryClient.clear()
    jest.useRealTimers()
  })

  test('uses the managed-user endpoint for an agent scope', async () => {
    jest.useFakeTimers()
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    await act(async () => {
      root.render(
        <QueryClientProvider client={queryClient}>
          <I18nextProvider i18n={i18n}>
            <LogUsernameFilterCombobox
              dataScope='managed'
              onValueChange={() => undefined}
            />
          </I18nextProvider>
        </QueryClientProvider>
      )
    })

    const trigger = container.querySelector<HTMLButtonElement>(
      'button[role="combobox"]'
    )
    await act(async () => trigger?.click())
    const input = document.querySelector<HTMLInputElement>(
      'input[placeholder="Search usernames..."]'
    )
    expect(input).not.toBeNull()

    await act(async () => {
      if (!input) return
      changeInputValue(input, 'alice')
      jest.advanceTimersByTime(400)
      await Promise.resolve()
    })

    expect(managedSearchCalls).toEqual(['', 'alice'])
    expect(searchCalls).toEqual([])

    await act(async () => root.unmount())
    queryClient.clear()
    jest.useRealTimers()
  })

  test('loads managed users when an agent opens the filter without a keyword', async () => {
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    await act(async () => {
      root.render(
        <QueryClientProvider client={queryClient}>
          <I18nextProvider i18n={i18n}>
            <LogUsernameFilterCombobox
              dataScope='managed'
              onValueChange={() => undefined}
            />
          </I18nextProvider>
        </QueryClientProvider>
      )
    })

    const trigger = container.querySelector<HTMLButtonElement>(
      'button[role="combobox"]'
    )
    await act(async () => {
      trigger?.click()
      await Promise.resolve()
    })

    expect(managedSearchCalls).toEqual([''])
    expect(document.body.textContent).toContain('managed-user (Managed User)')
    expect(searchCalls).toEqual([])

    await act(async () => root.unmount())
    queryClient.clear()
  })

  test('keeps the options popup inside a mobile filter drawer', async () => {
    const drawer = document.createElement('div')
    drawer.dataset.slot = 'drawer-content'
    const container = document.createElement('div')
    drawer.append(container)
    document.body.append(drawer)
    const root = createRoot(container)
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    await act(async () => {
      root.render(
        <QueryClientProvider client={queryClient}>
          <I18nextProvider i18n={i18n}>
            <LogUsernameFilterCombobox onValueChange={() => undefined} />
          </I18nextProvider>
        </QueryClientProvider>
      )
    })

    const trigger = container.querySelector<HTMLButtonElement>(
      'button[role="combobox"]'
    )
    await act(async () => trigger?.click())

    const popup = document.querySelector<HTMLElement>(
      '[data-slot="popover-content"]'
    )
    expect(popup).not.toBeNull()
    expect(popup?.closest('[data-slot="drawer-content"]')).toBe(drawer)

    await act(async () => root.unmount())
    queryClient.clear()
  })
})
