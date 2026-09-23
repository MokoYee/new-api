/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import assert from 'node:assert/strict'
import { afterAll, afterEach, describe, test } from 'vitest'

import { Window } from 'happy-dom'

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
  'KeyboardEvent',
  'PointerEvent',
  'MouseEvent',
  'FocusEvent',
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

const { act } = await import('react')
const { createRoot } = await import('react-dom/client')
const { createInstance } = await import('i18next')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { api } = await import('@/lib/api')
const { UserQuotaDialog } = await import('../user-quota-dialog')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

const reactTestGlobals = globalThis as typeof globalThis & {
  IS_REACT_ACT_ENVIRONMENT?: boolean
}
reactTestGlobals.IS_REACT_ACT_ENVIRONMENT = true

type ApiPost = (url: string, data?: unknown) => Promise<{ data: unknown }>
type MockableApi = { post: ApiPost }
type RenderedDialog = {
  host: HTMLDivElement
  root: ReturnType<typeof createRoot>
}

const apiClient = api as unknown as MockableApi
const originalPost = apiClient.post
let renderedDialog: RenderedDialog | null = null

async function renderDialog(onSuccess: () => void): Promise<void> {
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  renderedDialog = { host, root }

  await act(async () => {
    root.render(
      <I18nextProvider i18n={i18n}>
        <UserQuotaDialog
          open
          onOpenChange={() => undefined}
          userId={42}
          currentQuota={5_000_000}
          onSuccess={onSuccess}
        />
      </I18nextProvider>
    )
  })
}

function getInputByLabel(labelText: string): HTMLInputElement {
  const label = [...document.querySelectorAll<HTMLLabelElement>('label')].find(
    (candidate) => candidate.textContent?.trim() === labelText
  )
  assert.ok(label, `Expected label "${labelText}"`)
  assert.ok(label.htmlFor)
  const input = document.querySelector(`#${label.htmlFor}`)
  assert.ok(input instanceof domWindow.HTMLInputElement)
  return input as unknown as HTMLInputElement
}

async function changeInput(input: HTMLInputElement, value: string) {
  await act(async () => {
    const valueSetter = Object.getOwnPropertyDescriptor(
      domWindow.HTMLInputElement.prototype,
      'value'
    )?.set
    assert.ok(valueSetter)
    valueSetter.call(input, value)
    input.dispatchEvent(
      new domWindow.Event('input', { bubbles: true }) as unknown as Event
    )
  })
}

function findButton(text: string): HTMLButtonElement {
  const button = [
    ...document.querySelectorAll<HTMLButtonElement>('button'),
  ].find((candidate) => candidate.textContent?.trim() === text)
  assert.ok(button, `Expected button "${text}"`)
  return button
}

afterEach(async () => {
  apiClient.post = originalPost
  if (renderedDialog) {
    await act(async () => renderedDialog?.root.unmount())
    renderedDialog.host.remove()
    renderedDialog = null
  }
  document.body.replaceChildren()
})

afterAll(() => {
  domWindow.close()
})

describe('user quota dialog', () => {
  test('submits the optional user-visible note without preset copy', async () => {
    const payloads: Array<Record<string, unknown>> = []
    apiClient.post = async (url, data) => {
      assert.equal(url, '/api/user/manage')
      assert.ok(data && typeof data === 'object')
      payloads.push(data as Record<string, unknown>)
      return { data: { success: true } }
    }
    let successCount = 0
    await renderDialog(() => {
      successCount++
    })

    const amountInput = document.querySelector<HTMLInputElement>(
      '#quota-adjust-amount'
    )
    assert.ok(amountInput)
    const noteInput = getInputByLabel('Note (visible to user)')
    const exchangeRateInput = getInputByLabel('Exchange rate')
    assert.equal(noteInput.placeholder, '')
    assert.equal(noteInput.maxLength, 200)
    assert.equal(exchangeRateInput.placeholder, '1')
    assert.match(document.body.textContent || '', /Current default rate: 1/)

    await changeInput(amountInput, '10')
    await changeInput(noteInput, '  Customer-visible reason  ')
    await act(async () => {
      findButton('Confirm').click()
      await Promise.resolve()
    })

    assert.equal(payloads.length, 1)
    assert.deepEqual(payloads[0], {
      id: 42,
      action: 'add_quota',
      mode: 'add',
      value: 5_000_000,
      note: 'Customer-visible reason',
    })
    assert.equal(successCount, 1)
  })

  test('records a manual exchange rate without changing the quota value', async () => {
    const payloads: Array<Record<string, unknown>> = []
    apiClient.post = async (url, data) => {
      assert.equal(url, '/api/user/manage')
      assert.ok(data && typeof data === 'object')
      payloads.push(data as Record<string, unknown>)
      return { data: { success: true } }
    }
    await renderDialog(() => undefined)

    await changeInput(getInputByLabel('Amount (USD)'), '10')
    await changeInput(getInputByLabel('Exchange rate'), '6.8')
    await act(async () => {
      findButton('Confirm').click()
      await Promise.resolve()
    })

    assert.equal(payloads.length, 1)
    assert.deepEqual(payloads[0], {
      id: 42,
      action: 'add_quota',
      mode: 'add',
      value: 5_000_000,
      note: undefined,
      exchange_rate: 6.8,
    })
  })
})
