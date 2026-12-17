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
import i18next from 'i18next'
import { useState, useCallback } from 'react'

import { handleServerError } from '@/lib/handle-server-error'

import { requestOfficialPayment, isApiSuccess } from '../api'
import { getPaymentErrorTranslation } from '../lib'
import type { OfficialPaymentOrder } from '../types'

export interface OfficialQrPaymentOrder extends OfficialPaymentOrder {
  /** Payment type the order was created for */
  paymentType: string
}

function isOfficialPaymentOrder(data: unknown): data is OfficialPaymentOrder {
  if (!data || typeof data !== 'object') {
    return false
  }
  const order = data as Record<string, unknown>
  return (
    typeof order.trade_no === 'string' &&
    order.trade_no !== '' &&
    typeof order.qr_code === 'string' &&
    order.qr_code !== '' &&
    typeof order.money === 'string'
  )
}

/**
 * Hook for WeChat Pay / Alipay direct payment: creates the order and keeps
 * the QR code to show until the payer finishes or closes it.
 */
export function useOfficialQrPayment() {
  const [processing, setProcessing] = useState(false)
  const [order, setOrder] = useState<OfficialQrPaymentOrder | null>(null)

  const processOfficialQrPayment = useCallback(
    async (topupAmount: number, paymentType: string) => {
      setProcessing(true)
      try {
        const response = await requestOfficialPayment(paymentType, {
          amount: Math.floor(topupAmount),
        })
        if (isApiSuccess(response) && isOfficialPaymentOrder(response.data)) {
          setOrder({ ...response.data, paymentType })
          return true
        }

        const fallback =
          typeof response.data === 'string' && response.data.trim()
            ? response.data
            : i18next.t('Payment request failed')
        handleServerError(response, undefined, {
          title: getPaymentErrorTranslation(response) ?? fallback,
        })
        return false
      } catch (error) {
        handleServerError(error, i18next.t('Payment request failed'))
        return false
      } finally {
        setProcessing(false)
      }
    },
    []
  )

  const closeOrder = useCallback(() => setOrder(null), [])

  return { processing, order, processOfficialQrPayment, closeOrder }
}
