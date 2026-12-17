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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { useDataTable } from '@/components/data-table'
import { api } from '@/lib/api'

import { useInviteCodesColumns } from '../components/invite-codes-columns'
import { InviteCodesMobileList } from '../components/invite-codes-mobile-list'
import { InviteCodesMutateDrawer } from '../components/invite-codes-mutate-drawer'
import { InviteCodesProvider } from '../components/invite-codes-provider'
import type { InviteCode } from '../types'

const row: InviteCode = {
  id: 5,
  code: 'SAMPLE-CODE',
  group: 'vip',
  name: 'Members',
  status: 1,
  used_count: 3,
  max_uses: 3,
  expired_time: 0,
  created_time: 1,
  created_by: 1,
  updated_time: 1,
}

afterEach(() => vi.restoreAllMocks())

function MobileList({ items }: { items: InviteCode[] }) {
  const columns = useInviteCodesColumns()
  const { table } = useDataTable({ data: items, columns })
  return <InviteCodesMobileList table={table} isLoading={false} />
}

function renderManagement(children: React.ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <InviteCodesProvider>{children}</InviteCodesProvider>
    </QueryClientProvider>
  )
}

it('keeps the edit form disabled when the requested record fails to load', async () => {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/group/') return { data: { success: true, data: ['vip'] } }
    return { data: { success: false, message: 'Unavailable' } }
  })
  renderManagement(
    <InviteCodesMutateDrawer open onOpenChange={vi.fn()} currentRow={row} />
  )
  expect(await screen.findByRole('button', { name: 'Retry' })).toBeEnabled()
  expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
})

it('submits a batch without reusing the previously entered custom code', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: ['default', 'vip'] },
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: [row, row] } })
  const close = vi.fn()
  renderManagement(<InviteCodesMutateDrawer open onOpenChange={close} />)
  const code = await screen.findByLabelText('Invitation Code')
  await user.type(code, 'CUSTOM')
  const count = screen.getByRole('spinbutton', { name: 'Quantity' })
  await user.clear(count)
  await user.type(count, '2')
  expect(code).toBeDisabled()
  expect(code).toHaveValue('')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/invite_code/',
      expect.objectContaining({ count: 2, code: undefined })
    )
  )
  expect(close).toHaveBeenCalledWith(false)
})

it('shows the code, exhausted status and row actions on mobile', () => {
  renderManagement(<MobileList items={[row]} />)
  expect(screen.getByText(row.code)).toBeVisible()
  expect(screen.getByText('Exhausted')).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Copy invitation code' })
  ).toBeEnabled()
  expect(screen.getByRole('button', { name: 'Edit' })).toBeEnabled()
})
