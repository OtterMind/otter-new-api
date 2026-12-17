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
  act,
  render,
  renderHook,
  screen,
  waitFor,
} from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { TooltipProvider } from '@/components/ui/tooltip'
import {
  formatLogModelDiscount,
  renderAuditContent,
} from '@/features/usage-logs/lib/format'
import { useAuthStore } from '@/stores/auth-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { getPricing } from '../api'
import { ModelCard } from '../components/model-card'
import { ModelPriceCell } from '../components/model-price-cell'
import { usePricingData } from '../hooks/use-pricing-data'
import { getModelDiscountBadgeLabel } from '../lib/model-helpers'
import { formatPrice } from '../lib/price'
import type { PricingModel } from '../types'

vi.mock('../api', () => ({
  getPricing: vi.fn(),
}))

vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({
    status: { price: 1, usd_exchange_rate: 1 },
  }),
}))

const identityT = (key: string, opts?: Record<string, unknown>) => {
  if (!opts) return key
  return Object.entries(opts).reduce(
    (acc, [k, v]) => acc.replaceAll(`{{${k}}}`, String(v)),
    key
  )
}

function createWrapper(queryClient: QueryClient) {
  return function Wrapper(props: { children: ReactNode }) {
    return (
      <QueryClientProvider client={queryClient}>
        {props.children}
      </QueryClientProvider>
    )
  }
}

describe('Pricing and log model discount source display', () => {
  beforeEach(() => {
    useSystemConfigStore.getState().setConfig({
      currency: { ...DEFAULT_CURRENCY_CONFIG },
    })
    useAuthStore.getState().auth.reset('complete')
  })

  afterEach(() => {
    useAuthStore.getState().auth.reset('complete')
  })

  it('replaces guest reference prices after signing in', async () => {
    const catalog = {
      success: true,
      data: [
        {
          id: 1,
          model_name: 'shared',
          quota_type: 0,
          model_ratio: 1,
          completion_ratio: 1,
          enable_groups: ['default'],
        },
      ],
      vendors: [],
      group_ratio: { default: 1 },
      usable_group: { default: { desc: 'Default', ratio: 1 } },
      supported_endpoint: {},
      auto_groups: [],
    }
    vi.mocked(getPricing)
      .mockResolvedValueOnce({
        ...catalog,
        guest_reference_prices: true,
        user_model_discounts: { shared: 0.8 },
        model_discount_sources: { shared: 'group' },
      })
      .mockResolvedValueOnce(catalog)
    const { result } = renderHook(() => usePricingData(), {
      wrapper: createWrapper(new QueryClient()),
    })
    await waitFor(() => expect(result.current.guestReferencePrices).toBe(true))
    expect(result.current.models[0].user_model_discount).toBe(0.8)
    act(() =>
      useAuthStore
        .getState()
        .auth.setUser({ id: 7, username: 'alice', role: 1, group: 'default' })
    )
    await waitFor(() => expect(result.current.models).toHaveLength(1))
    await waitFor(() => expect(result.current.guestReferencePrices).toBe(false))
    expect(result.current.models[0].user_model_discount).toBeUndefined()
  })

  it('keys pricing query by user.group and maps model_discount_sources', async () => {
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    useAuthStore.getState().auth.setUser({
      id: 7,
      username: 'alice',
      role: 1,
      group: 'default',
    })

    vi.mocked(getPricing)
      .mockResolvedValueOnce({
        success: true,
        data: [
          {
            id: 1,
            model_name: 'gpt-4o',
            quota_type: 0,
            model_ratio: 1,
            completion_ratio: 1,
            enable_groups: ['default'],
          },
        ],
        vendors: [],
        group_ratio: { default: 1, vip: 2 },
        usable_group: { default: { desc: 'Default', ratio: 1 } },
        user_model_discounts: {},
        model_discount_sources: {},
        supported_endpoint: {},
        auto_groups: [],
      })
      .mockResolvedValueOnce({
        success: true,
        data: [
          {
            id: 1,
            model_name: 'gpt-4o',
            quota_type: 0,
            model_ratio: 1,
            completion_ratio: 1,
            enable_groups: ['vip'],
          },
        ],
        vendors: [],
        group_ratio: { default: 1, vip: 2 },
        usable_group: { vip: { desc: 'VIP', ratio: 2 } },
        user_model_discounts: { 'gpt-4o': 0.5 },
        model_discount_sources: { 'gpt-4o': 'group' },
        supported_endpoint: {},
        auto_groups: [],
      })

    const { result } = renderHook(() => usePricingData(), {
      wrapper: createWrapper(queryClient),
    })

    await waitFor(() => {
      expect(result.current.models).toHaveLength(1)
    })
    expect(result.current.models[0].user_model_discount).toBeUndefined()
    expect(getPricing).toHaveBeenCalledTimes(1)

    act(() => {
      useAuthStore.getState().auth.setUser({
        id: 7,
        username: 'alice',
        role: 1,
        group: 'vip',
      })
    })

    await waitFor(() => {
      expect(result.current.models[0].user_model_discount).toBe(0.5)
    })
    expect(result.current.models[0].model_discount_source).toBe('group')
    expect(getPricing).toHaveBeenCalledTimes(2)
  })

  it('shows group vs user discount source and applies effective multiplier once without doubling', () => {
    const groupDiscountedModel: PricingModel = {
      id: 1,
      model_name: 'gpt-4o',
      quota_type: 0,
      model_ratio: 1, // $2 / 1M base input
      completion_ratio: 1,
      enable_groups: ['vip'],
      group_ratio: { vip: 2 }, // 2x group ratio -> $4 before discount
      user_model_discount: 0.5, // 0.5x group discount -> $2 effective (never $1)
      model_discount_source: 'group',
    }

    expect(
      formatPrice(groupDiscountedModel, 'input', 'M', false, 1, 1, 'vip')
    ).toBe('$2')
    expect(
      formatPrice(
        { ...groupDiscountedModel, user_model_discount: 0 },
        'input',
        'M',
        false,
        1,
        1,
        'vip'
      )
    ).toBe('$0')
    expect(getModelDiscountBadgeLabel(groupDiscountedModel, identityT)).toBe(
      'Group 0.5x'
    )
    expect(
      getModelDiscountBadgeLabel(
        { user_model_discount: 0, model_discount_source: 'group' },
        identityT
      )
    ).toBe('Group Free')
    expect(
      getModelDiscountBadgeLabel(
        { user_model_discount: 0.5, model_discount_source: 'user' },
        identityT
      )
    ).toBe('Exclusive 0.5x')
    expect(
      getModelDiscountBadgeLabel(
        { user_model_discount: 0, model_discount_source: 'user' },
        identityT
      )
    ).toBe('Exclusive Free')

    render(
      <TooltipProvider>
        <ModelCard
          model={groupDiscountedModel}
          selectedGroup='vip'
          onClick={vi.fn()}
        />
        <ModelPriceCell
          model={groupDiscountedModel}
          options={{ selectedGroup: 'vip' }}
        />
      </TooltipProvider>
    )

    expect(screen.getAllByText('Group 0.5x')).toHaveLength(2)
    expect(screen.getAllByText(/\$2\b/).length).toBeGreaterThan(0)
    expect(screen.queryByText(/\$1\b/)).not.toBeInTheDocument()
  })

  it('formats log discount source, discount_group, zero/one values, and group audit entries', () => {
    expect(
      formatLogModelDiscount(
        {
          user_model_discount: 0.8,
          model_discount_source: 'group',
          discount_group: 'vip',
        },
        identityT
      )
    ).toEqual({
      label: 'Group Model Discount',
      value: '0.8x (vip)',
      summary: 'Group Model Discount (vip) 0.8x',
    })

    expect(
      formatLogModelDiscount(
        {
          user_model_discount: 0,
          model_discount_source: 'group',
          discount_group: 'vip',
        },
        identityT
      )
    ).toEqual({
      label: 'Group Model Discount',
      value: '0x (vip)',
      summary: 'Group Model Discount (vip) 0x',
    })

    expect(
      formatLogModelDiscount(
        {
          user_model_discount: 1,
          model_discount_source: 'user',
        },
        identityT
      )
    ).toEqual({
      label: 'Personal Model Discount',
      value: '1x',
      summary: 'Personal Model Discount 1x',
    })

    expect(
      formatLogModelDiscount({ user_model_discount: 0.6 }, identityT)
    ).toEqual({
      label: 'Model Discount',
      value: '0.6x',
      summary: 'Model Discount 0.6x',
    })

    expect(
      renderAuditContent(
        {
          op: {
            action: 'group.model_discounts_update',
            params: { group: 'vip', count: 3 },
          },
        },
        identityT
      )
    ).toBe('Updated model discounts for group vip (count: 3)')
  })
})
