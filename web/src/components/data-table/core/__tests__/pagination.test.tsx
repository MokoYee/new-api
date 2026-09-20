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
  getCoreRowModel,
  getPaginationRowModel,
  useReactTable,
} from '@tanstack/react-table'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { expect, it } from 'vitest'

import { CursorPagination, DataTablePagination } from '../pagination'

const rows = [{ id: 1 }, { id: 2 }, { id: 3 }]
const emptyRows: { id: number }[] = []

function Fixture(props: { empty?: boolean; compact?: boolean }) {
  const table = useReactTable({
    data: props.empty ? emptyRows : rows,
    columns: [{ accessorKey: 'id' }],
    getCoreRowModel: getCoreRowModel(),
    getPaginationRowModel: getPaginationRowModel(),
    initialState: { pagination: { pageIndex: 0, pageSize: 2 } },
  })
  return <DataTablePagination table={table} compact={props.compact} />
}

function CursorFixture() {
  const [page, setPage] = useState(1)
  const [pageCount, setPageCount] = useState(2)
  const goToPage = (nextPage: number) => {
    setPage(nextPage)
    setPageCount((current) => Math.max(current, nextPage + 1))
  }
  return (
    <CursorPagination
      currentPage={page}
      pageCount={pageCount}
      pageSize={20}
      onNext={() => goToPage(page + 1)}
      onPrevious={() => goToPage(page - 1)}
      onPageChange={goToPage}
      onPageSizeChange={() => undefined}
    />
  )
}

it('reveals cursor pages progressively and keeps the first page when collapsing numbers', async () => {
  const user = userEvent.setup()
  render(<CursorFixture />)

  expect(screen.getByRole('button', { name: 'Go to page 1' })).toBeVisible()
  expect(screen.getByRole('button', { name: 'Go to page 2' })).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Go to page 2' }))
  expect(screen.getByRole('button', { name: 'Go to page 3' })).toBeVisible()

  for (let index = 0; index < 5; index += 1) {
    await user.click(screen.getByRole('button', { name: 'Go to next page' }))
  }

  expect(screen.getByRole('button', { name: 'Go to page 1' })).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Go to page 2' })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Go to page 5' })).toBeVisible()
  expect(screen.getByRole('button', { name: 'Go to page 8' })).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'Go to page 5' }))
  expect(screen.getByRole('button', { name: 'Go to page 6' })).toBeVisible()
  expect(screen.getByRole('button', { name: 'Go to page 8' })).toBeVisible()
})

it('moves between pages in compact mode and disables the boundary actions', async () => {
  const user = userEvent.setup()
  render(<Fixture compact />)
  expect(screen.getByText('1 / 2')).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Go to previous page' })
  ).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Go to next page' }))
  expect(screen.getByText('2 / 2')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Go to next page' })).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Go to previous page' }))
  expect(screen.getByText('1 / 2')).toBeVisible()
})
it('shows a valid empty page with navigation disabled', () => {
  render(<Fixture empty compact />)
  expect(screen.getByText('1 / 1')).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Go to previous page' })
  ).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Go to next page' })).toBeDisabled()
})
it('keeps page size selection available in the default layout', () => {
  render(<Fixture />)
  expect(screen.getByRole('combobox')).toBeVisible()
})
