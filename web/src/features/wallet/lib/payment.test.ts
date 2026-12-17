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
import { describe, expect, test } from 'vitest'

import { PAYMENT_TYPES } from '../constants'
import type { TopupInfo } from '../types'
import {
  dispatchSelectedPayment,
  getMinTopupAmount,
  isOfficialQrPayment,
  isStripePayment,
  isWaffoPayment,
  isWaffoPancakePayment,
} from './payment'

describe('payment type classification', () => {
  test('keeps Waffo and Waffo Pancake on their dedicated flows', () => {
    expect(isWaffoPayment(PAYMENT_TYPES.WAFFO)).toBe(true)
    expect(isWaffoPayment(PAYMENT_TYPES.WAFFO_PANCAKE)).toBe(false)
    expect(isWaffoPancakePayment(PAYMENT_TYPES.WAFFO_PANCAKE)).toBe(true)
    expect(isWaffoPancakePayment(PAYMENT_TYPES.WAFFO)).toBe(false)
    expect(isStripePayment(PAYMENT_TYPES.STRIPE)).toBe(true)
  })
})

describe('payment dispatch', () => {
  test('keeps the selected Waffo method index through confirmation', async () => {
    const calls: string[] = []
    const success = await dispatchSelectedPayment(
      { name: 'Waffo Card', type: PAYMENT_TYPES.WAFFO },
      120,
      3,
      {
        regular: async () => {
          calls.push('regular')
          return false
        },
        waffo: async (amount, index) => {
          calls.push(`waffo:${amount}:${index}`)
          return true
        },
        waffoPancake: async () => {
          calls.push('pancake')
          return false
        },
      }
    )

    expect(success).toBe(true)
    expect(calls).toEqual(['waffo:120:3'])
  })

  test('does not create a Waffo order without a selected method index', async () => {
    let called = false
    const success = await dispatchSelectedPayment(
      { name: 'Waffo Card', type: PAYMENT_TYPES.WAFFO },
      120,
      null,
      {
        regular: async () => false,
        waffo: async () => {
          called = true
          return true
        },
        waffoPancake: async () => false,
      }
    )

    expect(success).toBe(false)
    expect(called).toBe(false)
  })
})

describe('WeChat Pay and Alipay direct payment', () => {
  test('sends direct types to the QR code flow and leaves Epay types on the regular flow', async () => {
    const calls: string[] = []
    const processors = {
      regular: async (_amount: number, type: string) => {
        calls.push(`regular:${type}`)
        return true
      },
      waffo: async () => false,
      waffoPancake: async () => false,
      officialQr: async (amount: number, type: string) => {
        calls.push(`qr:${amount}:${type}`)
        return true
      },
    }

    for (const type of [
      PAYMENT_TYPES.WECHAT_OFFICIAL,
      PAYMENT_TYPES.ALIPAY_OFFICIAL,
      PAYMENT_TYPES.ALIPAY,
      PAYMENT_TYPES.WECHAT,
    ]) {
      await dispatchSelectedPayment({ name: type, type }, 50, null, processors)
    }

    expect(calls).toEqual([
      'qr:50:wechat_official',
      'qr:50:alipay_official',
      'regular:alipay',
      'regular:wxpay',
    ])
    expect(isOfficialQrPayment(PAYMENT_TYPES.ALIPAY)).toBe(false)
  })

  test('uses the Epay minimum when only direct payment is enabled', () => {
    const topupInfo = {
      enable_online_topup: false,
      enable_stripe_topup: true,
      enable_alipay_official_topup: true,
      pay_methods: [],
      min_topup: 30,
      stripe_min_topup: 5,
      amount_options: [],
      discount: {},
    } satisfies TopupInfo

    expect(getMinTopupAmount(topupInfo)).toBe(30)
  })
})
