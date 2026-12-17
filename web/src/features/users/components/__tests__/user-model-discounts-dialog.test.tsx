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
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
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

function renderDialog(onOpenChange = vi.fn(), onSuccess = vi.fn()) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <UserModelDiscountsDialog
          open
          onOpenChange={onOpenChange}
          user={{ id: 42, username: 'alice' }}
          onSuccess={onSuccess}
        />
      </QueryClientProvider>
    </I18nextProvider>
  )
}

describe('UserModelDiscountsDialog', () => {
  it('suggests only enabled models, sorted and without duplicates', async () => {
    const get = vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
      if (url === '/api/models') {
        return { data: { success: true, data: { 1: ['BLOOMZ-7B'] } } }
      }
      if (url === '/api/channel/models_enabled') {
        return {
          data: { success: true, data: ['gpt-4o', 'claude-3-5', 'gpt-4o', ''] },
        }
      }
      return { data: { success: true, data: [] } }
    })

    renderDialog()
    const input = screen.getByPlaceholderText<HTMLInputElement>(
      'e.g. gpt-4o or claude-*'
    )
    await waitFor(() => {
      const models = Array.from(
        input.list?.options ?? [],
        (option) => option.value
      )
      expect(models).toEqual(['claude-3-5', 'gpt-4o'])
    })
    expect(get).not.toHaveBeenCalledWith('/api/models')
  })

  it('blocks replacement after a failed load until retry succeeds', async () => {
    const user = userEvent.setup()
    const put = vi.spyOn(api, 'put')
    vi.spyOn(api, 'get')
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValue({ data: { success: true, data: [] } })
    renderDialog()
    const retry = await screen.findByRole('button', { name: 'Retry' })
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Add' })).toBeDisabled()
    expect(put).not.toHaveBeenCalled()
    await user.click(retry)
    await screen.findByText('No model discounts configured')
    expect(screen.getByRole('button', { name: 'Add' })).toBeEnabled()
  })

  it('loads existing discounts, validates wildcard and time windows, adds a rule, and saves payload', async () => {
    const user = userEvent.setup()
    vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
      if (url === '/api/user/42/model_discounts') {
        return {
          data: {
            success: true,
            data: [
              {
                id: 1,
                user_id: 42,
                model_name: 'gpt-4o',
                discount: 0.8,
                effective_from: 1700000037,
                effective_to: 0,
                remark: 'vip',
              },
            ],
          },
        }
      }
      if (url === '/api/channel/models_enabled') {
        throw new Error('Channel read permission denied')
      }
      return { data: { success: true, data: [] } }
    })

    const putSpy = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true, data: [] },
    })
    const onOpenChange = vi.fn()
    const onSuccess = vi.fn()

    renderDialog(onOpenChange, onSuccess)

    await waitFor(() => {
      expect(screen.getByDisplayValue('gpt-4o')).toBeInTheDocument()
    })

    // Invalid middle wildcard shows an alert and is not added.
    const modelInput = screen.getByPlaceholderText('e.g. gpt-4o or claude-*')
    await user.type(modelInput, 'gpt-*-mini')
    await user.click(screen.getByRole('button', { name: 'Add' }))
    expect(screen.getByRole('alert')).toBeInTheDocument()

    // Inverted effective time window is rejected.
    await user.clear(modelInput)
    await user.type(modelInput, 'claude-*')
    const discountInputs = screen.getAllByLabelText('Discount')
    await user.clear(discountInputs[0])
    await user.type(discountInputs[0], '0.75')
    const startInputs = screen.getAllByLabelText('Effective From')
    const endInputs = screen.getAllByLabelText('Effective To')
    fireEvent.change(startInputs[0], { target: { value: '2026-12-20T10:00' } })
    fireEvent.change(endInputs[0], { target: { value: '2026-12-19T10:00' } })
    await user.click(screen.getByRole('button', { name: 'Add' }))
    expect(screen.getByRole('alert')).toBeInTheDocument()

    // Valid time window is accepted and serialized to Unix seconds.
    fireEvent.change(endInputs[0], { target: { value: '2026-12-25T10:00' } })
    await user.click(screen.getByRole('button', { name: 'Add' }))

    await waitFor(() => {
      expect(screen.getByDisplayValue('claude-*')).toBeInTheDocument()
    })

    const expectedFrom = Math.floor(
      new Date('2026-12-20T10:00').getTime() / 1000
    )
    const expectedTo = Math.floor(new Date('2026-12-25T10:00').getTime() / 1000)

    await user.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => {
      expect(putSpy).toHaveBeenCalledWith('/api/user/42/model_discounts', {
        items: [
          {
            model_name: 'gpt-4o',
            discount: 0.8,
            effective_from: 1700000037,
            effective_to: 0,
            remark: 'vip',
          },
          {
            model_name: 'claude-*',
            discount: 0.75,
            effective_from: expectedFrom,
            effective_to: expectedTo,
            remark: '',
          },
        ],
      })
    })
    expect(onOpenChange).toHaveBeenCalledWith(false)
    expect(onSuccess).toHaveBeenCalledTimes(1)
  })
})
