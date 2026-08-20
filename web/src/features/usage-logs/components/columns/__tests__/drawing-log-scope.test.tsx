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
import { describe, test } from 'node:test'

import { createInstance } from 'i18next'
import { renderToStaticMarkup } from 'react-dom/server'
import { I18nextProvider, initReactI18next } from 'react-i18next'

import { useDrawingLogsColumns } from '../drawing-logs-columns'

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

function DrawingColumnIds(props: {
  showAdminFields: boolean
  showUserFields: boolean
}) {
  const columns = useDrawingLogsColumns(
    props.showAdminFields,
    props.showUserFields
  )
  const ids = columns.map((column) => {
    if ('accessorKey' in column) return String(column.accessorKey)
    return String(column.id)
  })
  return <output>{ids.join(',')}</output>
}

function renderColumnIds(showAdminFields: boolean, showUserFields: boolean) {
  const markup = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <DrawingColumnIds
        showAdminFields={showAdminFields}
        showUserFields={showUserFields}
      />
    </I18nextProvider>
  )
  const text = markup.replaceAll(/<[^>]+>/g, '')
  return text.split(',')
}

describe('drawing log field scopes', () => {
  test('managed scope shows user and submit result without exposing channel', () => {
    const ids = renderColumnIds(false, true)

    assert.ok(ids.includes('user'))
    assert.ok(ids.includes('code'))
    assert.equal(ids.includes('channel_id'), false)
  })

  test('self scope keeps cross-user and administrator fields hidden', () => {
    const ids = renderColumnIds(false, false)

    assert.equal(ids.includes('user'), false)
    assert.equal(ids.includes('code'), false)
    assert.equal(ids.includes('channel_id'), false)
  })

  test('administrator scope retains channel and submit result fields', () => {
    const ids = renderColumnIds(true, true)

    assert.ok(ids.includes('user'))
    assert.ok(ids.includes('code'))
    assert.ok(ids.includes('channel_id'))
  })
})
