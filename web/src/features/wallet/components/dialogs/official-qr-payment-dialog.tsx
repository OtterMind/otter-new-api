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
import { useQuery } from '@tanstack/react-query'
import { Loader2 } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { useEffect } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getTopupStatus } from '../../api'
import {
  OFFICIAL_PAYMENT_POLL_INTERVAL_MS,
  PAYMENT_TYPES,
} from '../../constants'
import type { OfficialQrPaymentOrder } from '../../hooks/use-official-qr-payment'
import { getPaymentIcon } from '../../lib'

interface OfficialQrPaymentDialogProps {
  order: OfficialQrPaymentOrder | null
  onClose: () => void
  onPaid: () => void
}

/**
 * Shows the WeChat Pay / Alipay QR code and polls the order until the
 * payment notification has credited the wallet.
 */
export function OfficialQrPaymentDialog(props: OfficialQrPaymentDialogProps) {
  const { t } = useTranslation()
  const tradeNo = props.order?.trade_no ?? ''

  const statusQuery = useQuery({
    queryKey: ['wallet', 'topup-status', tradeNo],
    queryFn: async () => requireServerSuccess(await getTopupStatus(tradeNo)),
    enabled: tradeNo !== '',
    refetchInterval: (query) => {
      const status = query.state.data?.data?.status
      return status === undefined || status === 'pending'
        ? OFFICIAL_PAYMENT_POLL_INTERVAL_MS
        : false
    },
    refetchIntervalInBackground: true,
    meta: { errorToast: false },
  })
  const status = statusQuery.data?.data?.status

  const onPaid = props.onPaid
  useEffect(() => {
    if (status === 'success') {
      toast.success(t('Payment successful'))
      onPaid()
    }
  }, [status, onPaid, t])

  const isWechat = props.order?.paymentType === PAYMENT_TYPES.WECHAT_OFFICIAL
  const closed = status === 'failed' || status === 'expired'

  return (
    <Dialog
      open={props.order !== null}
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={t('Scan to pay')}
      description={
        isWechat
          ? t('Open WeChat and scan the QR code to pay')
          : t('Open Alipay and scan the QR code to pay')
      }
      contentClassName='sm:max-w-sm'
      footer={
        <>
          <Button variant='outline' onClick={props.onClose}>
            {t('Cancel')}
          </Button>
          <Button
            onClick={() => statusQuery.refetch()}
            disabled={closed || statusQuery.isFetching}
          >
            {t('I have paid')}
          </Button>
        </>
      }
    >
      {props.order && (
        <div className='flex flex-col items-center gap-4'>
          <div className='flex items-center gap-2 text-2xl font-semibold'>
            {getPaymentIcon(props.order.paymentType, 'h-5 w-5')}
            <span>¥{props.order.money}</span>
          </div>
          <div className='rounded-lg bg-white p-4'>
            <QRCodeSVG
              value={props.order.qr_code}
              size={200}
              role='img'
              aria-label={t('Payment QR code')}
            />
          </div>
          {closed ? (
            <Alert variant='destructive'>
              <AlertDescription>
                {t('This order can no longer be paid. Close it and try again.')}
              </AlertDescription>
            </Alert>
          ) : (
            <p
              className='text-muted-foreground flex items-center gap-2 text-sm'
              role='status'
            >
              <Loader2 className='h-4 w-4 animate-spin' aria-hidden='true' />
              {t('Waiting for payment...')}
            </p>
          )}
        </div>
      )}
    </Dialog>
  )
}
