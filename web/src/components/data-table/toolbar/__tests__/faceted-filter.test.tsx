import {
  getCoreRowModel,
  useReactTable,
  type ColumnFiltersState,
} from '@tanstack/react-table'
import {
  createEvent,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { expect, it } from 'vitest'

import { DataTableFacetedFilter } from '../faceted-filter'

const rows: { group: string }[] = []

function Fixture(props: { singleSelect?: boolean }) {
  const [columnFilters, setColumnFilters] = useState<ColumnFiltersState>([])
  const table = useReactTable({
    data: rows,
    columns: [{ accessorKey: 'group' }],
    state: { columnFilters },
    onColumnFiltersChange: setColumnFilters,
    getCoreRowModel: getCoreRowModel(),
    manualFiltering: true,
  })
  const selected = table.getColumn('group')?.getFilterValue() as
    | string[]
    | undefined

  return (
    <>
      <DataTableFacetedFilter
        column={table.getColumn('group')}
        title='Group'
        singleSelect={props.singleSelect}
        options={[
          { label: 'All Groups', value: 'all' },
          { label: 'ds-v4.1-0.38', value: 'ds-v4.1-0.38' },
          { label: '企业团队', value: 'enterprise' },
          { label: 'k3', value: 'k3' },
          { label: 'qwen3.8', value: 'qwen3.8' },
          { label: 'team-qwen-premium', value: 'team-qwen-premium' },
        ]}
      />
      <output aria-label='Selected groups'>
        {selected?.join(',') ?? 'none'}
      </output>
    </>
  )
}

it('keeps the current options while composing Chinese and filters after committing the candidate', async () => {
  const user = userEvent.setup()
  render(<Fixture singleSelect />)
  await user.click(screen.getByRole('button', { name: 'Group' }))
  const input = screen.getByPlaceholderText('Group')
  await user.click(input)

  fireEvent.compositionStart(input)
  fireEvent.change(input, { target: { value: 'qi' } })

  expect(input).toHaveValue('qi')
  expect(input).toHaveFocus()
  expect(screen.getByRole('option', { name: '企业团队' })).toBeVisible()
  expect(screen.getByRole('option', { name: 'qwen3.8' })).toBeVisible()
  const confirmation = createEvent.keyDown(input, {
    key: 'Enter',
    isComposing: true,
  })
  fireEvent(input, confirmation)
  expect(confirmation.defaultPrevented).toBe(false)
  expect(
    screen.getByRole('status', { name: 'Selected groups' })
  ).toHaveTextContent('none')

  fireEvent.change(input, { target: { value: '企业' } })
  fireEvent.compositionEnd(input)

  await waitFor(() => {
    expect(screen.getByRole('option', { name: '企业团队' })).toBeVisible()
    expect(
      screen.queryByRole('option', { name: 'qwen3.8' })
    ).not.toBeInTheDocument()
  })
  await user.keyboard('{ArrowDown}{Enter}')
  expect(
    screen.getByRole('status', { name: 'Selected groups' })
  ).toHaveTextContent('enterprise')
})

it('keeps focus while searching, supports fuzzy matching and empty results, and resets the search when reopened', async () => {
  const user = userEvent.setup()
  render(<Fixture singleSelect />)
  await user.click(screen.getByRole('button', { name: 'Group' }))
  const input = screen.getByPlaceholderText('Group')
  await user.type(input, 'qw38')

  await waitFor(() => {
    expect(screen.getByRole('option', { name: 'qwen3.8' })).toBeVisible()
    expect(screen.queryByRole('option', { name: 'k3' })).not.toBeInTheDocument()
  })
  expect(input).toHaveFocus()
  expect(
    screen.getByRole('status', { name: 'Selected groups' })
  ).toHaveTextContent('none')

  await user.clear(input)
  await user.type(input, 'missing')
  expect(await screen.findByText('No results found.')).toBeVisible()
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', { name: 'Group' }))
  expect(screen.getByPlaceholderText('Group')).toHaveValue('')
  expect(await screen.findByRole('option', { name: 'k3' })).toBeVisible()
})

it('preserves multiple selection and clearing after filtering', async () => {
  const user = userEvent.setup()
  render(<Fixture />)
  await user.click(screen.getByRole('button', { name: 'Group' }))
  await user.type(screen.getByPlaceholderText('Group'), 'qwen')
  await user.click(await screen.findByRole('option', { name: 'qwen3.8' }))
  await user.click(screen.getByRole('option', { name: 'team-qwen-premium' }))
  expect(
    screen.getByRole('status', { name: 'Selected groups' })
  ).toHaveTextContent('qwen3.8,team-qwen-premium')

  await user.clear(screen.getByPlaceholderText('Group'))
  await user.click(await screen.findByRole('option', { name: 'Clear filters' }))
  expect(
    screen.getByRole('status', { name: 'Selected groups' })
  ).toHaveTextContent('none')
})

it('replaces the selected group in single selection mode and clears it when clicked again', async () => {
  const user = userEvent.setup()
  render(<Fixture singleSelect />)
  await user.click(screen.getByRole('button', { name: 'Group' }))
  await user.click(screen.getByRole('option', { name: 'k3' }))
  await user.click(screen.getByRole('option', { name: 'qwen3.8' }))
  expect(
    screen.getByRole('status', { name: 'Selected groups' })
  ).toHaveTextContent('qwen3.8')
  await user.click(screen.getByRole('option', { name: 'qwen3.8' }))
  expect(
    screen.getByRole('status', { name: 'Selected groups' })
  ).toHaveTextContent('none')
})

it('uses a mobile input size and contains scrolling within the available popup height', async () => {
  const user = userEvent.setup()
  render(<Fixture />)
  await user.click(screen.getByRole('button', { name: 'Group' }))

  expect(screen.getByPlaceholderText('Group')).toHaveClass(
    'text-base',
    'md:text-sm'
  )
  expect(screen.getByRole('listbox')).toHaveClass(
    'min-h-0',
    'overscroll-contain'
  )
  expect(screen.getByRole('listbox').className).toContain('--available-height')
})
