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
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import {
  getDiscountModelSuggestions,
  getGroupModelDiscounts,
  getGroups,
  getUserModelDiscounts,
  updateGroupModelDiscounts,
  updateUserModelDiscounts,
} from '../../../api'
import { UserModelDiscountsDialog } from '../user-model-discounts-dialog'

vi.mock('../../../api', () => ({
  getGroups: vi.fn(),
  getGroupModelDiscounts: vi.fn(),
  updateGroupModelDiscounts: vi.fn(),
  getUserModelDiscounts: vi.fn(),
  updateUserModelDiscounts: vi.fn(),
  getDiscountModelSuggestions: vi.fn(),
}))

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}))

function createTestQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  })
}

describe('UserModelDiscountsDialog', () => {
  beforeEach(() => {
    vi.mocked(getDiscountModelSuggestions).mockResolvedValue([
      'gpt-4o',
      'claude-3-7-sonnet',
    ])
  })

  it('loads groups, enforces [0, 1] validation, preserves 0 and 1, saves and invalidates caches in group mode', async () => {
    const user = userEvent.setup()
    const queryClient = createTestQueryClient()
    const invalidateSpy = vi.spyOn(queryClient, 'invalidateQueries')
    const onOpenChange = vi.fn()

    vi.mocked(getGroups).mockResolvedValue({
      success: true,
      data: ['vip', 'pro'],
    })
    vi.mocked(getGroupModelDiscounts).mockResolvedValue({
      success: true,
      data: [
        {
          model_name: 'claude-*',
          discount: 0.8,
          effective_from: 0,
          effective_to: 0,
          remark: 'VIP promo',
        },
      ],
    })
    vi.mocked(updateGroupModelDiscounts).mockResolvedValue({
      success: true,
      data: [],
    })

    render(
      <QueryClientProvider client={queryClient}>
        <UserModelDiscountsDialog
          open
          mode='group'
          allowGroupSelect
          onOpenChange={onOpenChange}
        />
      </QueryClientProvider>
    )

    expect(await screen.findByDisplayValue('claude-*')).toBeInTheDocument()
    expect(getGroups).toHaveBeenCalledTimes(1)
    expect(getGroupModelDiscounts).toHaveBeenCalledWith('vip')

    const modelInput = screen.getByPlaceholderText('e.g. gpt-4o or claude-*')
    const discountInput = screen.getByLabelText('Discount', {
      selector: 'input[id$="-new-discount"]',
    })
    const remarkInput = screen.getByLabelText('Remark', {
      selector: 'input[id$="-new-remark"]',
    })
    const fromInput = screen.getByLabelText('Effective From', {
      selector: 'input[id$="-new-effective-from"]',
    })
    const toInput = screen.getByLabelText('Effective To', {
      selector: 'input[id$="-new-effective-to"]',
    })

    // Reject discount above 1 in group mode.
    await user.type(modelInput, 'gpt-4o')
    await user.clear(discountInput)
    await user.type(discountInput, '1.5')
    await user.click(screen.getByRole('button', { name: 'Add' }))

    expect(screen.getByRole('alert')).toHaveTextContent(
      'Discount for model gpt-4o must be between 0 and 1'
    )

    // Accept explicit 0 with window and remark.
    await user.clear(discountInput)
    await user.type(discountInput, '0')
    await user.type(remarkInput, 'Free tier')
    fireEvent.change(fromInput, { target: { value: '2026-01-01T00:00:00' } })
    fireEvent.change(toInput, { target: { value: '2026-12-31T23:59:59' } })
    await user.click(screen.getByRole('button', { name: 'Add' }))

    expect(screen.getByDisplayValue('gpt-4o')).toBeInTheDocument()
    expect(screen.getByText('Free')).toBeInTheDocument()

    // Accept explicit 1 as well.
    await user.type(modelInput, 'o3-mini')
    await user.clear(discountInput)
    await user.type(discountInput, '1')
    await user.click(screen.getByRole('button', { name: 'Add' }))
    expect(screen.getByText('1x')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => {
      expect(updateGroupModelDiscounts).toHaveBeenCalledTimes(1)
    })
    const [savedGroup, savedItems] = vi.mocked(updateGroupModelDiscounts).mock
      .calls[0]
    expect(savedGroup).toBe('vip')
    expect(savedItems).toHaveLength(3)
    expect(savedItems[0]).toMatchObject({
      model_name: 'claude-*',
      discount: 0.8,
      effective_from: 0,
      effective_to: 0,
      remark: 'VIP promo',
    })
    expect(savedItems[1]).toMatchObject({
      model_name: 'gpt-4o',
      discount: 0,
      remark: 'Free tier',
    })
    expect(savedItems[1].effective_from).toBeGreaterThan(0)
    expect(savedItems[1].effective_to).toBeGreaterThan(
      savedItems[1].effective_from
    )
    expect(savedItems[2]).toMatchObject({
      model_name: 'o3-mini',
      discount: 1,
      effective_from: 0,
      effective_to: 0,
    })

    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: ['group-model-discounts'],
    })
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: ['group-model-discount-counts'],
    })
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: ['pricing'],
    })
  })

  it('clears all group discount rules and submits an empty items array', async () => {
    const user = userEvent.setup()
    const queryClient = createTestQueryClient()

    vi.mocked(getGroupModelDiscounts).mockResolvedValue({
      success: true,
      data: [
        {
          model_name: 'gpt-4o',
          discount: 0.5,
          effective_from: 0,
          effective_to: 0,
          remark: '',
        },
      ],
    })
    vi.mocked(updateGroupModelDiscounts).mockResolvedValue({
      success: true,
      data: [],
    })

    render(
      <QueryClientProvider client={queryClient}>
        <UserModelDiscountsDialog
          open
          mode='group'
          group='vip'
          onOpenChange={vi.fn()}
        />
      </QueryClientProvider>
    )

    expect(await screen.findByDisplayValue('gpt-4o')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Clear all' }))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => {
      expect(updateGroupModelDiscounts).toHaveBeenCalledWith('vip', [])
    })
  })

  it('shows inherited group discounts with override/fallback status in personal mode without saving inherited rules as personal', async () => {
    const user = userEvent.setup()
    const queryClient = createTestQueryClient()

    vi.mocked(getUserModelDiscounts).mockResolvedValue({
      success: true,
      data: [
        {
          id: 10,
          user_id: 42,
          model_name: 'gpt-4o',
          discount: 1,
          effective_from: 0,
          effective_to: 0,
          remark: 'Restore full price',
        },
        {
          id: 11,
          user_id: 42,
          model_name: 'o3-mini',
          discount: 0.5,
          effective_from: 1_000_000_000,
          effective_to: 1_000_003_600,
          remark: 'Expired override',
        },
      ],
    })
    vi.mocked(getGroupModelDiscounts).mockResolvedValue({
      success: true,
      data: [
        {
          model_name: 'gpt-4o',
          discount: 0.7,
          effective_from: 0,
          effective_to: 0,
          remark: 'VIP rate',
        },
        {
          model_name: 'o3-mini',
          discount: 0.8,
          effective_from: 0,
          effective_to: 0,
          remark: 'VIP fallback',
        },
        {
          model_name: 'claude-*',
          discount: 0.6,
          effective_from: 0,
          effective_to: 0,
          remark: 'Inherited only',
        },
      ],
    })
    vi.mocked(updateUserModelDiscounts).mockResolvedValue({
      success: true,
      data: [],
    })

    render(
      <QueryClientProvider client={queryClient}>
        <UserModelDiscountsDialog
          open
          user={{ id: 42, username: 'alice', group: 'vip' }}
          onOpenChange={vi.fn()}
        />
      </QueryClientProvider>
    )

    const inheritedSection = await screen.findByRole('region', {
      name: 'Inherited Group Discounts',
    })
    expect(within(inheritedSection).getByText('vip')).toBeInTheDocument()
    expect(within(inheritedSection).getByText('Overridden')).toBeInTheDocument()
    expect(
      within(inheritedSection).getByText(/Personal override: 1x \(full price\)/)
    ).toBeInTheDocument()
    expect(
      within(inheritedSection).getByText('Fallback active')
    ).toBeInTheDocument()
    expect(within(inheritedSection).getByText('Inherited')).toBeInTheDocument()

    // Personal mode still allows multipliers > 1 (up to 100) and never writes inherited rules.
    const modelInput = screen.getByPlaceholderText('e.g. gpt-4o or claude-*')
    const discountInput = screen.getByLabelText('Discount', {
      selector: 'input[id$="-new-discount"]',
    })
    await user.type(modelInput, 'gemini-2.5-pro')
    await user.clear(discountInput)
    await user.type(discountInput, '2.5')
    await user.click(screen.getByRole('button', { name: 'Add' }))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => {
      expect(updateUserModelDiscounts).toHaveBeenCalledTimes(1)
    })
    const [savedUserId, savedPersonalItems] = vi.mocked(
      updateUserModelDiscounts
    ).mock.calls[0]
    expect(savedUserId).toBe(42)
    expect(savedPersonalItems.map((item) => item.model_name)).toEqual([
      'gpt-4o',
      'o3-mini',
      'gemini-2.5-pro',
    ])
    expect(
      savedPersonalItems.some((item) => item.model_name === 'claude-*')
    ).toBe(false)
  })
})
