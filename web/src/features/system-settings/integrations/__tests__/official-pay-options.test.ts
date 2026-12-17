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

import {
  buildOfficialPayUpdates,
  type OfficialPaySettingsValues,
} from '../official-pay-options'

const saved: OfficialPaySettingsValues = {
  WechatPayEnabled: false,
  WechatPayAppID: 'wx-app',
  WechatPayMchID: '1900000001',
  WechatPayMchSerialNo: 'SERIAL',
  WechatPayMchPrivateKey: '',
  WechatPayAPIv3Secret: '',
  AlipayEnabled: false,
  AlipaySandbox: false,
  AlipayAppID: '2021000000000001',
  AlipayAppPrivateKey: '',
  AlipayPublicKey: 'ALIPAY-PUBLIC',
}

describe('WeChat Pay and Alipay settings updates', () => {
  test('leaves saved secrets alone when their fields stay blank', () => {
    expect(
      buildOfficialPayUpdates({ ...saved, WechatPayEnabled: true }, saved)
    ).toEqual([{ key: 'payment_setting.wechat_pay_enabled', value: 'true' }])
  })

  test('sends only changed fields, trimmed, including newly entered secrets', () => {
    expect(
      buildOfficialPayUpdates(
        {
          ...saved,
          WechatPayMchID: ' 1900000002 ',
          WechatPayAPIv3Secret: ' 0123456789abcdef0123456789abcdef ',
          AlipayPublicKey: 'ALIPAY-PUBLIC ',
        },
        saved
      )
    ).toEqual([
      { key: 'payment_setting.wechat_pay_mch_id', value: '1900000002' },
      {
        key: 'payment_setting.wechat_pay_api_v3_secret',
        value: '0123456789abcdef0123456789abcdef',
      },
    ])
  })
})
