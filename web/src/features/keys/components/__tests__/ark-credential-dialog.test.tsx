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
import { afterAll, afterEach, describe, test } from 'vitest'

const domWindow = new Window()
const domGlobals = [
  'window',
  'document',
  'navigator',
  'HTMLElement',
  'HTMLButtonElement',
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
const { ArkCredentialDialog } = await import('../dialogs/ark-credential-dialog')
const { API_KEY_STATUS } = await import('../../constants')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

const reactTestGlobals = globalThis as typeof globalThis & {
  IS_REACT_ACT_ENVIRONMENT?: boolean
}
reactTestGlobals.IS_REACT_ACT_ENVIRONMENT = true

type ApiMethod = (...args: unknown[]) => Promise<{ data: unknown }>
type MockableApi = { get: ApiMethod; post: ApiMethod }
type RenderedDialog = {
  host: HTMLDivElement
  root: ReturnType<typeof createRoot>
}

const apiClient = api as unknown as MockableApi
const originalGet = apiClient.get
const originalPost = apiClient.post
let renderedDialog: RenderedDialog | null = null

const apiKey = {
  id: 42,
  name: 'Production key',
  key: 'masked',
  status: API_KEY_STATUS.ENABLED,
  remain_quota: 100,
  used_quota: 0,
  unlimited_quota: false,
  expired_time: -1,
  created_time: 1,
  accessed_time: 0,
  group: 'default',
  auto_groups: null,
  cross_group_retry: false,
  model_limits_enabled: false,
  model_limits: '',
  allow_ips: '',
  allow_user_quota_query: false,
}

async function renderDialog(
  open: boolean,
  onOpenChange: (open: boolean) => void
): Promise<void> {
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  renderedDialog = { host, root }

  await act(async () => {
    root.render(
      <I18nextProvider i18n={i18n}>
        <ArkCredentialDialog
          open={open}
          onOpenChange={onOpenChange}
          apiKey={apiKey}
        />
      </I18nextProvider>
    )
  })
}

async function waitForText(text: string): Promise<void> {
  if (document.body.textContent?.includes(text)) return

  await new Promise<void>((resolve, reject) => {
    const observer = new MutationObserver(() => {
      if (!document.body.textContent?.includes(text)) return
      clearTimeout(timeoutId)
      observer.disconnect()
      resolve()
    })
    const timeoutId = setTimeout(() => {
      observer.disconnect()
      reject(new Error(`Expected text "${text}": ${document.body.textContent}`))
    }, 1500)
    observer.observe(document.body, {
      childList: true,
      characterData: true,
      subtree: true,
    })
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
  apiClient.get = originalGet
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

describe('Ark credential dialog', () => {
  test('does not request credential metadata until opened', async () => {
    let getCount = 0
    apiClient.get = async () => {
      getCount++
      return { data: { success: true, data: { exists: false } } }
    }

    await renderDialog(false, () => undefined)

    assert.equal(getCount, 0)
  })

  test('generates credentials once and requires explicit saved confirmation', async () => {
    const getCalls: unknown[][] = []
    const postCalls: unknown[][] = []
    const openChanges: boolean[] = []
    const copiedValues: string[] = []
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: async (value: string) => {
          copiedValues.push(value)
        },
      },
    })
    apiClient.get = async (...args) => {
      getCalls.push(args)
      return { data: { success: true, data: { exists: false } } }
    }
    apiClient.post = async (...args) => {
      postCalls.push(args)
      return {
        data: {
          success: true,
          data: {
            access_key: 'AKAP-test-access',
            secret_key: 'test-secret==',
            created_time: 1_786_600_000,
          },
        },
      }
    }

    await renderDialog(true, (open) => openChanges.push(open))
    await waitForText('Credentials have not been created')
    assert.equal(
      document.body.textContent?.includes(
        'Each API key keeps one active credential. The Secret Key is shown only when created.'
      ),
      true
    )
    assert.equal(
      document.body.textContent?.includes('Credentials have not been created'),
      true
    )
    assert.equal(
      document.body.textContent?.includes(
        'Generate credentials for signing asset API requests with this API key.'
      ),
      false
    )
    assert.equal(getCalls.length, 1)
    assert.equal(getCalls[0][0], '/api/token/42/ark-credential')
    assert.deepEqual(getCalls[0][1], {
      headers: { 'Cache-Control': 'no-store' },
      skipBusinessError: true,
      skipErrorHandler: true,
    })

    await act(async () => {
      findButton('Create credentials').click()
      await Promise.resolve()
    })
    await waitForText('test-secret==')
    assert.equal(postCalls.length, 1)
    assert.equal(postCalls[0][0], '/api/token/42/ark-credential')
    assert.equal(document.body.textContent?.includes('AKAP-test-access'), true)
    const copyAllButton = findButton('Copy all')
    assert.equal(
      copyAllButton.getAttribute('aria-label'),
      'Copy all credentials'
    )
    await act(async () => copyAllButton.click())
    assert.deepEqual(copiedValues, ['AKAP-test-access\ntest-secret=='])
    assert.equal(copiedValues[0].includes('BYTEPLUS_'), false)
    assert.equal(document.body.textContent?.includes('Reset'), false)
    assert.equal(
      document.querySelector('[data-slot="dialog-close"]'),
      null,
      'one-time secret view must not expose the standard close button'
    )

    await act(async () => {
      renderedDialog?.root.render(
        <I18nextProvider i18n={i18n}>
          <ArkCredentialDialog
            open
            onOpenChange={(open) => openChanges.push(open)}
            apiKey={{ ...apiKey }}
          />
        </I18nextProvider>
      )
    })
    assert.equal(getCalls.length, 1)
    assert.equal(document.body.textContent?.includes('test-secret=='), true)

    await act(async () => {
      document.dispatchEvent(
        new domWindow.KeyboardEvent('keydown', {
          bubbles: true,
          key: 'Escape',
        }) as unknown as KeyboardEvent
      )
    })
    assert.deepEqual(openChanges, [])
    assert.equal(document.body.textContent?.includes('test-secret=='), true)

    await act(async () => findButton('I have saved it').click())
    assert.deepEqual(openChanges, [false])
    assert.equal(document.body.textContent?.includes('test-secret=='), false)
  })

  test('cannot close while credential generation outcome is unknown', async () => {
    const openChanges: boolean[] = []
    let resolveCreation: ((value: { data: unknown }) => void) | undefined
    apiClient.get = async () => ({
      data: { success: true, data: { exists: false } },
    })
    apiClient.post = async () =>
      new Promise<{ data: unknown }>((resolve) => {
        resolveCreation = resolve
      })

    await renderDialog(true, (open) => openChanges.push(open))
    await waitForText('Credentials have not been created')
    await act(async () => {
      findButton('Create credentials').click()
      await Promise.resolve()
    })

    assert.equal(
      document.querySelector('[data-slot="dialog-close"]'),
      null,
      'generation in progress must not expose the standard close button'
    )
    await act(async () => {
      document.dispatchEvent(
        new domWindow.KeyboardEvent('keydown', {
          bubbles: true,
          key: 'Escape',
        }) as unknown as KeyboardEvent
      )
    })
    assert.deepEqual(openChanges, [])

    await act(async () => {
      resolveCreation?.({
        data: {
          success: true,
          data: {
            access_key: 'AKAP-pending-access',
            secret_key: 'pending-secret==',
            created_time: 1_786_600_000,
          },
        },
      })
      await Promise.resolve()
    })
    await waitForText('pending-secret==')
  })

  test('shows only the Access Key for an existing credential', async () => {
    apiClient.get = async () => ({
      data: {
        success: true,
        data: {
          exists: true,
          access_key: 'AKAP-existing',
          created_time: 1_786_600_000,
        },
      },
    })

    await renderDialog(true, () => undefined)
    await waitForText('AKAP-existing')

    assert.equal(document.body.textContent?.includes('Secret Key'), false)
    assert.equal(document.body.textContent?.includes('Production key'), false)
    assert.equal(
      document.body.textContent?.includes('Create credentials'),
      false
    )
    assert.equal(document.body.textContent?.includes('Reset'), false)
    assert.ok(findButton('Regenerate AK/SK'))
  })

  test('requires confirmation before rotating and shows the new secret once', async () => {
    const postCalls: unknown[][] = []
    const openChanges: boolean[] = []
    apiClient.get = async () => ({
      data: {
        success: true,
        data: {
          exists: true,
          access_key: 'AKAP-existing',
          created_time: 1_786_600_000,
        },
      },
    })
    apiClient.post = async (...args) => {
      postCalls.push(args)
      return {
        data: {
          success: true,
          data: {
            access_key: 'AKAP-rotated',
            secret_key: 'rotated-secret==',
            created_time: 1_786_600_100,
          },
        },
      }
    }

    await renderDialog(true, (open) => openChanges.push(open))
    await waitForText('AKAP-existing')
    await act(async () => findButton('Regenerate AK/SK').click())
    await waitForText('Regenerate AK/SK?')
    assert.equal(postCalls.length, 0)
    assert.equal(
      document.body.textContent?.includes(
        'The current AK/SK will stop working immediately. The new Secret Key will be shown only once.'
      ),
      true
    )

    await act(async () => findButton('Cancel').click())
    assert.equal(postCalls.length, 0)
    assert.equal(document.body.textContent?.includes('AKAP-existing'), true)

    await act(async () => findButton('Regenerate AK/SK').click())
    await waitForText('Regenerate AK/SK?')
    await act(async () => {
      findButton('Regenerate').click()
      await Promise.resolve()
    })
    await waitForText('rotated-secret==')
    assert.equal(postCalls.length, 1)
    assert.equal(postCalls[0][0], '/api/token/42/ark-credential/rotate')
    assert.deepEqual(postCalls[0][1], { access_key: 'AKAP-existing' })
    assert.deepEqual(postCalls[0][2], {
      headers: { 'Cache-Control': 'no-store' },
      skipBusinessError: true,
      skipErrorHandler: true,
    })
    assert.equal(document.body.textContent?.includes('AKAP-existing'), false)
    assert.equal(document.body.textContent?.includes('AKAP-rotated'), true)
    assert.equal(
      document.querySelector('[data-slot="dialog-close"]'),
      null,
      'one-time rotated secret must not expose the standard close button'
    )

    await act(async () => findButton('I have saved it').click())
    assert.deepEqual(openChanges, [false])
    assert.equal(document.body.textContent?.includes('rotated-secret=='), false)
  })

  test('shows one server message for a failed credential creation request', async () => {
    apiClient.get = async () => ({
      data: { success: true, data: { exists: false } },
    })
    apiClient.post = async () => {
      throw {
        isAxiosError: true,
        message: 'Request failed with status code 409',
        response: {
          data: { success: false, message: 'Ark credential already exists' },
          status: 409,
        },
      }
    }

    await renderDialog(true, () => undefined)
    await waitForText('Credentials have not been created')
    await act(async () => {
      findButton('Create credentials').click()
      await Promise.resolve()
    })
    await waitForText('Ark credential already exists')

    const matches = document.body.textContent?.match(
      /Ark credential already exists/g
    )
    assert.equal(matches?.length, 1)
  })
})
