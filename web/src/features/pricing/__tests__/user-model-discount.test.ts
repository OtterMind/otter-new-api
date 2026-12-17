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
import { describe, expect, it } from 'vitest'

import {
  getDisplayGroupRatio,
  getUserModelDiscount,
} from '../lib/model-helpers'
import {
  formatFixedPrice,
  formatGroupPrice,
  formatPrice,
  formatRequestPrice,
} from '../lib/price'
import type { PricingModel } from '../types'

function makeModel(overrides: Partial<PricingModel> = {}): PricingModel {
  return {
    id: 1,
    model_name: 'gpt-4o',
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 2,
    enable_groups: ['default', 'vip'],
    group_ratio: { default: 1, vip: 2 },
    ...overrides,
  }
}

describe('user model discount pricing helpers', () => {
  it('defaults to 1 when discount is absent or invalid and preserves explicit zero', () => {
    expect(getUserModelDiscount(makeModel())).toBe(1)
    expect(getUserModelDiscount(makeModel({ user_model_discount: 0 }))).toBe(0)
    expect(getUserModelDiscount(makeModel({ user_model_discount: 0.8 }))).toBe(
      0.8
    )
    expect(getUserModelDiscount(makeModel({ user_model_discount: -1 }))).toBe(1)
  })

  it('multiplies display group ratio by user model discount for both best-group and selected-group views', () => {
    const model = makeModel({ user_model_discount: 0.5 })
    expect(getDisplayGroupRatio(model)).toBe(0.5)
    expect(getDisplayGroupRatio(model, 'vip')).toBe(1)

    const freeModel = makeModel({ user_model_discount: 0 })
    expect(getDisplayGroupRatio(freeModel)).toBe(0)
    expect(getDisplayGroupRatio(freeModel, 'vip')).toBe(0)
  })

  it('applies user model discount to token and fixed-price formatters', () => {
    const tokenModel = makeModel({ user_model_discount: 0.5 })
    const undiscountedTokenModel = makeModel()
    expect(formatPrice(tokenModel, 'input', 'M')).not.toBe(
      formatPrice(undiscountedTokenModel, 'input', 'M')
    )
    expect(
      formatGroupPrice(
        tokenModel,
        'vip',
        'input',
        'M',
        false,
        1,
        1,
        tokenModel.group_ratio ?? {}
      )
    ).toBe(
      formatGroupPrice(
        undiscountedTokenModel,
        'default',
        'input',
        'M',
        false,
        1,
        1,
        undiscountedTokenModel.group_ratio ?? {}
      )
    )

    const fixedModel = makeModel({
      quota_type: 1,
      model_price: 0.1,
      user_model_discount: 0.5,
    })
    const undiscountedFixed = makeModel({
      quota_type: 1,
      model_price: 0.1,
    })
    expect(formatRequestPrice(fixedModel)).not.toBe(
      formatRequestPrice(undiscountedFixed)
    )
    expect(
      formatFixedPrice(
        fixedModel,
        'vip',
        false,
        1,
        1,
        fixedModel.group_ratio ?? {}
      )
    ).toBe(
      formatFixedPrice(
        undiscountedFixed,
        'default',
        false,
        1,
        1,
        undiscountedFixed.group_ratio ?? {}
      )
    )
  })
})
