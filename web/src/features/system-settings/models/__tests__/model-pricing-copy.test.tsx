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

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { Window } from 'happy-dom'
import { afterAll, afterEach, describe, test } from 'vitest'

import { copyModelPricingData } from '../model-pricing-copy'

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

const { act, createRef } = await import('react')
const { createRoot } = await import('react-dom/client')
const { createInstance } = await import('i18next')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { ModelPricingCopyDialog } = await import('../model-pricing-copy-dialog')
const { ModelPricingEditorPanel } = await import('../model-pricing-sheet')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

const reactTestGlobals = globalThis as typeof globalThis & {
  IS_REACT_ACT_ENVIRONMENT?: boolean
}
reactTestGlobals.IS_REACT_ACT_ENVIRONMENT = true

let renderedRoot: ReturnType<typeof createRoot> | null = null
let renderedHost: HTMLDivElement | null = null

async function renderDialog(
  onCopy: (name: string) => void,
  onOpenChange: (open: boolean) => void = () => undefined
) {
  renderedHost = document.createElement('div')
  document.body.append(renderedHost)
  renderedRoot = createRoot(renderedHost)

  await act(async () => {
    renderedRoot?.render(
      <I18nextProvider i18n={i18n}>
        <ModelPricingCopyDialog
          open
          sourceName='source-model'
          existingModelNames={['source-model', 'existing-model']}
          onOpenChange={onOpenChange}
          onCopy={onCopy}
        />
      </I18nextProvider>
    )
  })
}

async function renderCopiedPricingEditor(allowNameEdit: boolean) {
  const editorRef = createRef<{
    commitDraft: () => Promise<{
      name: string
    } | null>
  }>()
  renderedHost = document.createElement('div')
  document.body.append(renderedHost)
  renderedRoot = createRoot(renderedHost)

  await act(async () => {
    renderedRoot?.render(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider
          client={(() => {
            const client = new QueryClient({
              defaultOptions: { queries: { retry: false } },
            })
            client.setQueryData(['status'], null)
            client.setQueryData(['pricing', 'anonymous'], {
              data: [],
              vendors: [],
            })
            return client
          })()}
        >
          <ModelPricingEditorPanel
            ref={editorRef}
            editData={{
              name: 'source-model-copy',
              ratio: '1',
              billingMode: 'per-token',
            }}
            allowNameEdit={allowNameEdit}
            existingModelNames={['source-model', 'source-model-copy']}
          />
        </QueryClientProvider>
      </I18nextProvider>
    )
  })

  return editorRef
}

function getInput(): HTMLInputElement {
  const input = document.querySelector<HTMLInputElement>('input[name="name"]')
  assert.ok(input)
  return input
}

function findButton(text: string): HTMLButtonElement {
  const button = [
    ...document.querySelectorAll<HTMLButtonElement>('button'),
  ].find((candidate) => candidate.textContent?.trim() === text)
  assert.ok(button, `Expected button "${text}"`)
  return button
}

async function changeInput(value: string) {
  const input = getInput()
  const valueSetter = Object.getOwnPropertyDescriptor(
    domWindow.HTMLInputElement.prototype,
    'value'
  )?.set
  assert.ok(valueSetter)

  await act(async () => {
    valueSetter.call(input, value)
    input.dispatchEvent(
      new domWindow.Event('input', { bubbles: true }) as unknown as Event
    )
  })
}

async function submitCopy() {
  await act(async () => {
    findButton('Copy').click()
    await Promise.resolve()
  })
}

afterEach(async () => {
  if (renderedRoot) await act(async () => renderedRoot?.unmount())
  renderedHost?.remove()
  document.body.replaceChildren()
  renderedRoot = null
  renderedHost = null
})

afterAll(() => {
  domWindow.close()
})

describe('model pricing copy', () => {
  test('copies every pricing field while replacing only the model name', () => {
    const source = {
      name: 'source-model',
      price: '0.5',
      ratio: '1.2',
      cacheRatio: '0.1',
      createCacheRatio: '1.25',
      completionRatio: '4',
      imageRatio: '2',
      audioRatio: '3',
      audioCompletionRatio: '5',
      billingMode: 'tiered_expr' as const,
      billingExpr: 'fixed(1)',
      requestRuleExpr: 'request_rule("default", true)',
    }

    const copied = copyModelPricingData(source, '  copied-model  ')

    assert.deepEqual(copied, { ...source, name: 'copied-model' })
    assert.equal(source.name, 'source-model')
  })

  test('rejects an empty copied model name', async () => {
    let copiedName = ''
    await renderDialog((name) => {
      copiedName = name
    })
    await changeInput('')

    await submitCopy()

    assert.equal(copiedName, '')
    assert.equal(
      document.body.textContent?.includes('Model name is required'),
      true
    )
  })

  test('suggests an editable copied model name', async () => {
    const copiedNames: string[] = []
    await renderDialog((name) => copiedNames.push(name))

    const input = getInput()
    assert.equal(input.value, 'source-model-copy')
    assert.equal(input.disabled, false)
    assert.equal(input.readOnly, false)

    await changeInput('source-model-custom')
    await submitCopy()

    assert.deepEqual(copiedNames, ['source-model-custom'])
  })

  test('allows a copied model name to be revised before saving', async () => {
    const editorRef = await renderCopiedPricingEditor(true)
    const input = getInput()
    assert.equal(input.value, 'source-model-copy')
    assert.equal(input.disabled, false)

    await changeInput('source-model-custom')
    const committed: Array<{ name: string } | null> = []
    await act(async () => {
      committed.push((await editorRef.current?.commitDraft()) ?? null)
    })

    assert.equal(committed[0]?.name, 'source-model-custom')
  })

  test('keeps ordinary existing model names locked', async () => {
    await renderCopiedPricingEditor(false)

    assert.equal(getInput().disabled, true)
  })

  test('rejects an existing model name during copied draft revision', async () => {
    const editorRef = await renderCopiedPricingEditor(true)
    await changeInput('source-model')

    const committed: Array<{ name: string } | null> = []
    await act(async () => {
      committed.push((await editorRef.current?.commitDraft()) ?? null)
    })

    assert.equal(committed[0], null)
    assert.equal(
      document.body.textContent?.includes(
        'A model with this name already exists.'
      ),
      true
    )
  })

  test('rejects a copied model name that already exists', async () => {
    let copiedName = ''
    await renderDialog((name) => {
      copiedName = name
    })
    await changeInput('existing-model')

    await submitCopy()

    assert.equal(copiedName, '')
    assert.equal(
      document.body.textContent?.includes(
        'A model with this name already exists.'
      ),
      true
    )
  })

  test('trims the new model name and closes after copying', async () => {
    const copiedNames: string[] = []
    const openChanges: boolean[] = []
    await renderDialog(
      (name) => copiedNames.push(name),
      (open) => openChanges.push(open)
    )
    await changeInput('  copied-model  ')

    await submitCopy()

    assert.deepEqual(copiedNames, ['copied-model'])
    assert.deepEqual(openChanges, [false])
  })
})
