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
import { beforeEach, describe, expect, it, vi } from 'vitest'

import {
  getDiscountModelSuggestions,
  getGroupModelDiscountCounts,
  getGroupModelDiscounts,
  updateGroupModelDiscounts,
} from '@/features/users/api'

import { GroupRatioVisualEditor } from '../group-ratio-visual-editor'

vi.mock('@/features/users/api', () => ({
  getGroups: vi.fn().mockResolvedValue({ success: true, data: ['vip'] }),
  getGroupModelDiscountCounts: vi.fn(),
  getGroupModelDiscounts: vi.fn(),
  updateGroupModelDiscounts: vi.fn(),
  getUserModelDiscounts: vi.fn(),
  updateUserModelDiscounts: vi.fn(),
  getDiscountModelSuggestions: vi.fn(),
}))

function createTestQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  })
}

describe('GroupRatioVisualEditor group model discounts', () => {
  beforeEach(() => {
    vi.mocked(getGroupModelDiscountCounts).mockResolvedValue({
      success: true,
      data: { vip: 2 },
    })
    vi.mocked(getGroupModelDiscounts).mockResolvedValue({
      success: true,
      data: [
        {
          model_name: 'gpt-4o',
          discount: 0.8,
          effective_from: 0,
          effective_to: 0,
          remark: 'VIP',
        },
      ],
    })
    vi.mocked(getDiscountModelSuggestions).mockResolvedValue(['gpt-4o'])
    vi.mocked(updateGroupModelDiscounts).mockResolvedValue({
      success: true,
      data: [],
    })
  })

  it('shows rule count and opens group model discounts dialog for saved groups while disabling unsaved groups', async () => {
    const user = userEvent.setup()
    const queryClient = createTestQueryClient()

    render(
      <QueryClientProvider client={queryClient}>
        <GroupRatioVisualEditor
          section='pricing'
          onSectionChange={vi.fn()}
          groupRatio={JSON.stringify({ vip: 0.8, draft_group: 1 })}
          topupGroupRatio='{}'
          userUsableGroups='{"vip":"VIP group"}'
          groupGroupRatio='{}'
          autoGroups='[]'
          defaultUseAutoGroupField={null}
          maxTokenAutoGroupsField={null}
          groupSpecialUsableGroup='{}'
          onChange={vi.fn()}
        />
      </QueryClientProvider>
    )

    const vipDiscountButton = await screen.findByRole('button', {
      name: 'Model Discounts (2)',
    })
    expect(vipDiscountButton).toBeEnabled()
    expect(vipDiscountButton).toHaveTextContent('2')

    const unsavedButton = screen.getByRole('button', {
      name: 'Model Discounts',
    })
    expect(unsavedButton).toBeDisabled()

    await user.click(vipDiscountButton)

    await waitFor(() => {
      expect(getGroupModelDiscounts).toHaveBeenCalledWith('vip')
    })
    expect(
      await screen.findByRole('heading', { name: 'Group Model Discounts' })
    ).toBeInTheDocument()
    expect(await screen.findByDisplayValue('gpt-4o')).toBeInTheDocument()
  })
})
