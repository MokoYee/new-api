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
import assert from 'node:assert/strict'

import { Window } from 'happy-dom'
import { afterAll, describe, test } from 'vitest'

const domWindow = new Window()
const domGlobals = [
  'window',
  'document',
  'navigator',
  'HTMLElement',
  'SVGElement',
  'Node',
  'Element',
  'Event',
  'CustomEvent',
  'MutationObserver',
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

const { act } = await import('react')
const { createRoot } = await import('react-dom/client')
const { createInstance } = await import('i18next')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { DynamicPricingBreakdown } =
  await import('../dynamic-pricing-breakdown.tsx')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: {
    en: {
      translation: {
        'Base amount per image': 'Base amount per image',
        'Base amount per second': 'Base amount per second',
        Image: 'Image',
        'Image count pricing': 'Image count pricing',
        'Image pricing matrix': 'Image pricing matrix',
        'Image generation output up to 2.61 MP':
          'Image generation output up to 2.61 MP',
        'Layer decomposition output above 2.61 MP':
          'Layer decomposition output above 2.61 MP',
        'Layer decomposition output up to 2.61 MP':
          'Layer decomposition output up to 2.61 MP',
        'Input image after the first free image':
          'Input image after the first free image',
        'Output image above 2.61 MP': 'Output image above 2.61 MP',
        'Output image up to 2.61 MP': 'Output image up to 2.61 MP',
        'Special billing expression': 'Special billing expression',
        Second: 'Second',
        'Unable to parse structured pricing':
          'Unable to parse structured pricing',
      },
    },
  },
})

const reactTestGlobals = globalThis as typeof globalThis & {
  IS_REACT_ACT_ENVIRONMENT?: boolean
}
reactTestGlobals.IS_REACT_ACT_ENVIRONMENT = true

describe('Seedream pricing display', () => {
  afterAll(() => {
    domWindow.close()
  })

  test('renders the image matrix instead of the unsupported-expression state', async () => {
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)

    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <DynamicPricingBreakdown billingExpr='tier("seedream_5_pro", fixed(max(in_img - 1, 0) * 0.02 + (out_img - out_img_large) * 0.3 + out_img_large * 0.6))' />
        </I18nextProvider>
      )
    })

    assert.equal(container.textContent?.includes('Image pricing matrix'), true)
    assert.equal(
      container.textContent?.includes('Output image above 2.61 MP'),
      true
    )
    assert.equal(
      container.textContent?.includes('Unable to parse structured pricing'),
      false
    )
    assert.equal(container.textContent?.includes('Tiered price table'), false)
    assert.equal(container.textContent?.includes('seedream_5_pro'), false)

    await act(async () => root.unmount())
    container.remove()
  })

  test('renders the per-second video matrix instead of the unsupported-expression state', async () => {
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)

    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <DynamicPricingBreakdown billingExpr='param("resolution") == "720p" ? tier("720p", fixed(param("duration") * 0.6)) : tier("1080p", fixed(param("duration") * 1))' />
        </I18nextProvider>
      )
    })

    assert.equal(container.textContent?.includes('Video pricing matrix'), true)
    assert.equal(
      container.textContent?.includes('Base amount per second'),
      true
    )
    assert.equal(container.textContent?.includes('/ Second'), true)
    assert.equal(
      container.textContent?.includes('Unable to parse structured pricing'),
      false
    )

    await act(async () => root.unmount())
    container.remove()
  })

  test('renders both Seedream Pro generation modes', async () => {
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)

    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <DynamicPricingBreakdown billingExpr='param("layer_decomposition") == true ? tier("seedream_5_pro_layer", fixed(max(in_img - 1, 0) * 0.0029411764705882353 + (out_img - out_img_large) * 0.022058823529411765 + out_img_large * 0.04411764705882353)) : tier("seedream_5_pro_generation", fixed(max(in_img - 1, 0) * 0.0029411764705882353 + (out_img - out_img_large) * 0.04411764705882353 + out_img_large * 0.08823529411764706))' />
        </I18nextProvider>
      )
    })

    assert.equal(
      container.textContent?.includes(
        'Layer decomposition output up to 2.61 MP'
      ),
      true
    )
    assert.equal(
      container.textContent?.includes('Image generation output up to 2.61 MP'),
      true
    )
    assert.equal(
      container.textContent?.includes('Unable to parse structured pricing'),
      false
    )

    await act(async () => root.unmount())
    container.remove()
  })

  test('uses compact row height for tier tables embedded in log details', async () => {
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)

    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <DynamicPricingBreakdown
            compact
            billingExpr='tier("480p_720p", c * 6.765)'
          />
        </I18nextProvider>
      )
    })

    const table = container.querySelector('table')
    assert.ok(table)
    assert.equal(table.classList.contains('[&_tbody>tr]:h-10'), true)

    await act(async () => root.unmount())
    container.remove()
  })
})
