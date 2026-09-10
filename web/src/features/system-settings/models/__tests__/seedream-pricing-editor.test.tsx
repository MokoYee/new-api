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
import { afterAll, describe, test } from 'vitest'

import { Window } from 'happy-dom'

const domWindow = new Window()
const domGlobals = [
  'window',
  'document',
  'navigator',
  'HTMLElement',
  'HTMLButtonElement',
  'HTMLInputElement',
  'HTMLTextAreaElement',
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

const mediaQuery = domWindow.matchMedia('(max-width: 640px)')
Object.defineProperty(mediaQuery, 'matches', {
  configurable: true,
  value: false,
})
Object.defineProperty(domWindow, 'matchMedia', {
  configurable: true,
  value: () => mediaQuery,
})

const { act, useState } = await import('react')
const { createRoot } = await import('react-dom/client')
const { createInstance } = await import('i18next')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { TieredPricingEditor } = await import('../tiered-pricing-editor')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

const reactTestGlobals = globalThis as typeof globalThis & {
  IS_REACT_ACT_ENVIRONMENT?: boolean
}
reactTestGlobals.IS_REACT_ACT_ENVIRONMENT = true

const initialExpression =
  'tier("seedream_5_pro", fixed(max(in_img - 1, 0) * 0.02 + (out_img - out_img_large) * 0.3 + out_img_large * 0.6))'

function Harness() {
  const [billingExpr, setBillingExpr] = useState(initialExpression)
  const [requestRuleExpr, setRequestRuleExpr] = useState('')

  return (
    <I18nextProvider i18n={i18n}>
      <TieredPricingEditor
        modelName='doubao-seedream-5-0-pro'
        billingExpr={billingExpr}
        requestRuleExpr={requestRuleExpr}
        onBillingExprChange={setBillingExpr}
        onRequestRuleExprChange={setRequestRuleExpr}
      />
      <output data-testid='billing-expression'>{billingExpr}</output>
    </I18nextProvider>
  )
}

function WanHarness() {
  const [billingExpr, setBillingExpr] = useState(
    'param("resolution") == "720p" ? tier("720p", fixed(param("duration") * 0.6)) : tier("1080p", fixed(param("duration") * 1))'
  )
  const [requestRuleExpr, setRequestRuleExpr] = useState('')

  return (
    <I18nextProvider i18n={i18n}>
      <TieredPricingEditor
        modelName='wan2.7-i2v-2026-04-25'
        billingExpr={billingExpr}
        requestRuleExpr={requestRuleExpr}
        onBillingExprChange={setBillingExpr}
        onRequestRuleExprChange={setRequestRuleExpr}
      />
      <output data-testid='billing-expression'>{billingExpr}</output>
    </I18nextProvider>
  )
}

function TimeTierHarness() {
  const [billingExpr, setBillingExpr] = useState(
    '((hour("Asia/Shanghai") >= 9 && hour("Asia/Shanghai") < 12) || (hour("Asia/Shanghai") >= 14 && hour("Asia/Shanghai") < 18)) ? tier("peak", p * 0.441176470588 + cr * 0.014705882353 + c * 1.323529411765) : tier("off_peak", p * 0.220588235294 + cr * 0.007352941176 + c * 0.661764705882)'
  )
  const [requestRuleExpr, setRequestRuleExpr] = useState('')

  return (
    <I18nextProvider i18n={i18n}>
      <TieredPricingEditor
        modelName='DeepSeek-V4-Flash'
        billingExpr={billingExpr}
        requestRuleExpr={requestRuleExpr}
        onBillingExprChange={setBillingExpr}
        onRequestRuleExprChange={setRequestRuleExpr}
      />
      <output data-testid='billing-expression'>{billingExpr}</output>
    </I18nextProvider>
  )
}

function changeInputValue(input: HTMLInputElement, value: string) {
  const valueSetter = Object.getOwnPropertyDescriptor(
    domWindow.HTMLInputElement.prototype,
    'value'
  )?.set
  assert.ok(valueSetter)
  valueSetter.call(input, value)
  input.dispatchEvent(
    new domWindow.Event('input', { bubbles: true }) as unknown as Event
  )
}

async function selectEditorMode(container: ParentNode, label: string) {
  const trigger = container.querySelector<HTMLButtonElement>(
    'button[data-slot="select-trigger"]'
  )
  assert.ok(trigger)
  await act(async () => trigger.click())

  const option = [
    ...document.querySelectorAll<HTMLElement>('[data-slot="select-item"]'),
  ].find((candidate) => candidate.textContent === label)
  assert.ok(option)
  await act(async () => option.click())
}

describe('Seedream pricing editor mode switching', () => {
  afterAll(() => {
    domWindow.close()
  })

  test('keeps a visual price editable and round-trips through expression mode', async () => {
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)

    await act(async () => root.render(<Harness />))
    assert.equal(container.textContent?.includes('Image pricing matrix'), true)

    const standardOutputRow = [...container.querySelectorAll('div')].find(
      (element) =>
        element.firstElementChild?.textContent === 'Output image up to 2.61 MP'
    )
    const standardOutputInput =
      standardOutputRow?.querySelector<HTMLInputElement>('input')
    assert.ok(standardOutputInput)

    await act(async () => changeInputValue(standardOutputInput, '0.31'))
    const expressionOutput = container.querySelector<HTMLOutputElement>(
      '[data-testid="billing-expression"]'
    )
    assert.ok(expressionOutput)
    assert.equal(expressionOutput.textContent?.includes('* 0.31'), true)

    await selectEditorMode(container, 'Expression editor')
    const rawEditor = container.querySelector<HTMLTextAreaElement>('textarea')
    assert.ok(rawEditor)
    assert.equal(rawEditor.value, expressionOutput.textContent)
    assert.equal(container.textContent?.includes('Expression error'), false)

    await selectEditorMode(container, 'Visual editor')
    assert.equal(container.textContent?.includes('Image pricing matrix'), true)
    assert.equal(container.textContent?.includes('Expression error'), false)
    const restoredPrice = [...container.querySelectorAll('div')]
      .find(
        (element) =>
          element.firstElementChild?.textContent ===
          'Output image up to 2.61 MP'
      )
      ?.querySelector<HTMLInputElement>('input')
    assert.ok(restoredPrice)
    assert.equal(restoredPrice.value, '0.31')
    assert.equal(expressionOutput.textContent?.includes('* 0.31'), true)

    await act(async () => root.unmount())
    container.remove()
  })

  test('keeps per-second video pricing editable across editor modes', async () => {
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)

    await act(async () => root.render(<WanHarness />))
    assert.equal(container.textContent?.includes('Video pricing matrix'), true)
    assert.equal(container.textContent?.includes('Price per second'), true)

    const row720p = [...container.querySelectorAll('div')].find(
      (element) => element.firstElementChild?.textContent === '720p'
    )
    const priceInput = row720p?.querySelector<HTMLInputElement>('input')
    assert.ok(priceInput)
    await act(async () => changeInputValue(priceInput, '0.65'))

    const expressionOutput = container.querySelector<HTMLOutputElement>(
      '[data-testid="billing-expression"]'
    )
    assert.ok(expressionOutput)
    assert.equal(expressionOutput.textContent?.includes('* 0.65'), true)

    await selectEditorMode(container, 'Expression editor')
    assert.equal(container.textContent?.includes('Expression error'), false)
    await selectEditorMode(container, 'Visual editor')
    assert.equal(container.textContent?.includes('Video pricing matrix'), true)
    assert.equal(expressionOutput.textContent?.includes('* 0.65'), true)

    await act(async () => root.unmount())
    container.remove()
  })

  test('keeps time-based expressions when visual mode cannot represent them', async () => {
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)

    await act(async () => root.render(<TimeTierHarness />))
    const expressionOutput = container.querySelector<HTMLOutputElement>(
      '[data-testid="billing-expression"]'
    )
    assert.ok(expressionOutput)
    const originalExpression = expressionOutput.textContent

    await selectEditorMode(container, 'Visual editor')

    const rawEditor = container.querySelector<HTMLTextAreaElement>('textarea')
    assert.ok(rawEditor)
    assert.equal(rawEditor.value, originalExpression)
    assert.equal(expressionOutput.textContent, originalExpression)

    await act(async () => root.unmount())
    container.remove()
  })

  test('applies Wan and Seedream presets converted at 6.8 CNY per USD', async () => {
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)

    await act(async () => root.render(<Harness />))
    const expressionOutput = container.querySelector<HTMLOutputElement>(
      '[data-testid="billing-expression"]'
    )
    assert.ok(expressionOutput)

    const wanPreset = [...container.querySelectorAll('button')].find(
      (button) => button.textContent === 'Wan 2.7 Video'
    )
    assert.ok(wanPreset)
    await act(async () => wanPreset.click())
    assert.equal(
      expressionOutput.textContent,
      'param("resolution") == "720p" ? tier("720p", fixed(param("duration") * 0.08823529411764706)) : tier("1080p", fixed(param("duration") * 0.14705882352941177))'
    )

    const wan3Preset = [...container.querySelectorAll('button')].find(
      (button) => button.textContent === 'Wan 3.x Video'
    )
    assert.ok(wan3Preset)
    await act(async () => wan3Preset.click())
    assert.equal(
      expressionOutput.textContent,
      'param("resolution") == "480p" ? tier("480p", fixed(param("duration") * 0)) : param("resolution") == "720p" ? tier("720p", fixed(param("duration") * 0)) : tier("1080p", fixed(param("duration") * 0))'
    )
    assert.equal(container.textContent?.includes('480p'), true)

    const moreTemplates = [...container.querySelectorAll('button')].find(
      (button) => button.textContent === 'More templates...'
    )
    assert.ok(moreTemplates)
    await act(async () => moreTemplates.click())

    const seedreamProPreset = [...container.querySelectorAll('button')].find(
      (button) => button.textContent === 'Seedream 5.0 Pro'
    )
    assert.ok(seedreamProPreset)
    await act(async () => seedreamProPreset.click())
    assert.equal(
      expressionOutput.textContent,
      'tier("seedream_5_pro", fixed(max(in_img - 1, 0) * 0.0029411764705882353 + (out_img - out_img_large) * 0.04411764705882353 + out_img_large * 0.08823529411764706))'
    )

    const seedreamLitePreset = [...container.querySelectorAll('button')].find(
      (button) => button.textContent === 'Seedream 5.0 Lite'
    )
    assert.ok(seedreamLitePreset)
    await act(async () => seedreamLitePreset.click())
    assert.equal(
      expressionOutput.textContent,
      'tier("seedream_5_lite", fixed(out_img * 0.03235294117647059))'
    )

    await act(async () => root.unmount())
    container.remove()
  })
})
