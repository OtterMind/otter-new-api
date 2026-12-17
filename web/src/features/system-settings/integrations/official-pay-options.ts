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
import { z } from 'zod'

export const officialPaySettingsSchema = z.object({
  WechatPayEnabled: z.boolean(),
  WechatPayAppID: z.string(),
  WechatPayMchID: z.string(),
  WechatPayMchSerialNo: z.string(),
  WechatPayMchPrivateKey: z.string(),
  WechatPayAPIv3Secret: z.string(),
  AlipayEnabled: z.boolean(),
  AlipaySandbox: z.boolean(),
  AlipayAppID: z.string(),
  AlipayAppPrivateKey: z.string(),
  AlipayPublicKey: z.string(),
})

export type OfficialPaySettingsValues = z.infer<
  typeof officialPaySettingsSchema
>

// Secrets are never returned by the options API, so a blank field keeps
// the saved value instead of clearing it.
const SECRET_FIELDS = new Set<keyof OfficialPaySettingsValues>([
  'WechatPayMchPrivateKey',
  'WechatPayAPIv3Secret',
  'AlipayAppPrivateKey',
])

const OPTION_KEYS: Record<keyof OfficialPaySettingsValues, string> = {
  WechatPayEnabled: 'payment_setting.wechat_pay_enabled',
  WechatPayAppID: 'payment_setting.wechat_pay_app_id',
  WechatPayMchID: 'payment_setting.wechat_pay_mch_id',
  WechatPayMchSerialNo: 'payment_setting.wechat_pay_mch_serial_no',
  WechatPayMchPrivateKey: 'payment_setting.wechat_pay_mch_private_key',
  WechatPayAPIv3Secret: 'payment_setting.wechat_pay_api_v3_secret',
  AlipayEnabled: 'payment_setting.alipay_enabled',
  AlipaySandbox: 'payment_setting.alipay_sandbox',
  AlipayAppID: 'payment_setting.alipay_app_id',
  AlipayAppPrivateKey: 'payment_setting.alipay_app_private_key',
  AlipayPublicKey: 'payment_setting.alipay_public_key',
}

export function buildOfficialPayUpdates(
  values: OfficialPaySettingsValues,
  initial: OfficialPaySettingsValues
): Array<{ key: string; value: string }> {
  const updates: Array<{ key: string; value: string }> = []
  for (const field of Object.keys(OPTION_KEYS) as Array<
    keyof OfficialPaySettingsValues
  >) {
    const raw = values[field]
    const value = typeof raw === 'string' ? raw.trim() : raw
    if (SECRET_FIELDS.has(field) && value === '') continue
    const initialRaw = initial[field]
    const initialValue =
      typeof initialRaw === 'string' ? initialRaw.trim() : initialRaw
    if (value === initialValue) continue
    updates.push({ key: OPTION_KEYS[field], value: String(value) })
  }
  return updates
}
