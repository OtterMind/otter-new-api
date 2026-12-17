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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { UserModelDiscountsDialog } from '../dialogs/user-model-discounts-dialog'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('Group discount selection', () => {
  it('opens from the cached user list and saves only the selected group', async () => {
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    client.setQueryData(['groups'], {
      success: true,
      data: ['vip', 'other', 'auto'],
    })
    const user = userEvent.setup()
    vi.spyOn(api, 'get').mockImplementation(async (url: string, config) => {
      const data =
        url === '/api/group/model_discounts'
          ? [
              {
                model_name: `${(config?.params as { group: string } | undefined)?.group}-model`,
                discount: 0.75,
                effective_from: 0,
                effective_to: 0,
              },
            ]
          : []
      return { data: { success: true, data } }
    })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true, data: [] } })
    render(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <UserModelDiscountsDialog
            open
            mode='group'
            allowGroupSelect
            onOpenChange={vi.fn()}
          />
        </QueryClientProvider>
      </I18nextProvider>
    )
    await screen.findByDisplayValue('vip-model')
    await user.click(screen.getByRole('combobox', { name: 'User Group' }))
    await user.click(await screen.findByRole('option', { name: 'other' }))
    await screen.findByDisplayValue('other-model')
    expect(screen.queryByDisplayValue('vip-model')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Clear all' }))
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/group/model_discounts', {
        group: 'other',
        items: [],
      })
    )
  })
})
