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
import { afterAll, beforeEach, describe, expect, test } from 'bun:test'

import { Window } from 'happy-dom'

const domWindow = new Window()
const copiedValues: string[] = []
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

Object.defineProperty(domWindow.navigator, 'clipboard', {
  configurable: true,
  value: {
    writeText: async (value: string) => {
      copiedValues.push(value)
    },
  },
})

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
const { LogModelFilterCombobox } = await import('../log-model-filter-combobox')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: {
    en: {
      translation: {
        'Model Name': 'Model Name',
        'Search models...': 'Search models...',
        'No models found': 'No models found',
        'All Models': 'All Models',
        'Copy model name': 'Copy model name',
        'Copied!': 'Copied!',
        Copied: 'Copied',
      },
    },
  },
})

async function renderModelFilter(container: HTMLElement, value: string) {
  const root = createRoot(container)
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })

  await act(async () => {
    root.render(
      <QueryClientProvider client={queryClient}>
        <I18nextProvider i18n={i18n}>
          <LogModelFilterCombobox
            value={value}
            onValueChange={() => undefined}
          />
        </I18nextProvider>
      </QueryClientProvider>
    )
  })
  return { root, queryClient }
}

describe('model filter interaction', () => {
  beforeEach(() => {
    copiedValues.length = 0
    document.body.replaceChildren()
  })

  afterAll(() => {
    domWindow.close()
  })

  test('keeps the options popup inside a mobile filter drawer', async () => {
    const drawer = document.createElement('div')
    drawer.dataset.slot = 'drawer-content'
    const container = document.createElement('div')
    drawer.append(container)
    document.body.append(drawer)
    const { root, queryClient } = await renderModelFilter(
      container,
      'claude-haiku-4-5-20251001'
    )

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

  test('copies the selected model from the dedicated button', async () => {
    const container = document.createElement('div')
    document.body.append(container)
    const model = 'claude-haiku-4-5-20251001'
    const { root, queryClient } = await renderModelFilter(container, model)

    const copyButton = container.querySelector<HTMLButtonElement>(
      'button[aria-label="Copy model name"]'
    )
    expect(copyButton).not.toBeNull()
    await act(async () => {
      copyButton?.click()
      await Promise.resolve()
    })

    expect(copiedValues).toEqual([model])

    await act(async () => root.unmount())
    queryClient.clear()
  })
})
