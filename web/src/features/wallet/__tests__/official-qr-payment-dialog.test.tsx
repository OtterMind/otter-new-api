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
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import { api } from '@/lib/api'

import { OfficialQrPaymentDialog } from '../components/dialogs/official-qr-payment-dialog'

const i18n = createInstance()

beforeEach(async () => {
  await i18n.use(initReactI18next).init({
    lng: 'en',
    fallbackLng: false,
    nsSeparator: false,
    resources: { en },
    interpolation: { escapeValue: false },
  })
})

afterEach(() => {
  vi.restoreAllMocks()
})

const order = {
  trade_no: 'USR7NOabcdef1765900000',
  qr_code: 'weixin://wxpay/bizpayurl?pr=test',
  money: '14.60',
  paymentType: 'wechat_official',
}

function mockOrderStatuses(statuses: string[]) {
  const get = vi.spyOn(api, 'get')
  for (const status of statuses) {
    get.mockResolvedValueOnce({
      data: { success: true, data: { trade_no: order.trade_no, status } },
    })
  }
  return get
}

function renderDialog(onPaid = vi.fn(), onClose = vi.fn()) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <I18nextProvider i18n={i18n}>
        <OfficialQrPaymentDialog
          order={order}
          onClose={onClose}
          onPaid={onPaid}
        />
      </I18nextProvider>
    </QueryClientProvider>
  )
  return { onPaid, onClose }
}

it('shows the QR code and amount, then reports the order paid once its status turns success', async () => {
  const get = mockOrderStatuses(['pending', 'success'])
  const { onPaid } = renderDialog()

  expect(
    await screen.findByRole('img', { name: 'Payment QR code' })
  ).toBeVisible()
  expect(screen.getByText('¥14.60')).toBeVisible()
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Waiting for payment...'
  )
  expect(onPaid).not.toHaveBeenCalled()

  await userEvent.click(screen.getByRole('button', { name: 'I have paid' }))

  await waitFor(() => expect(onPaid).toHaveBeenCalledTimes(1))
  expect(get).toHaveBeenCalledWith('/api/user/topup/status', {
    params: { trade_no: order.trade_no },
  })
})

it('tells the payer to start over when the order can no longer be paid', async () => {
  mockOrderStatuses(['failed'])
  const { onPaid, onClose } = renderDialog()

  expect(
    await screen.findByText(
      'This order can no longer be paid. Close it and try again.'
    )
  ).toBeVisible()
  expect(screen.getByRole('button', { name: 'I have paid' })).toBeDisabled()
  expect(onPaid).not.toHaveBeenCalled()

  await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(onClose).toHaveBeenCalled()
})
