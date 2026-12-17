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
import type { TFunction } from 'i18next'
import { describe, expect, it } from 'vitest'

import { INVITE_CODE_STATUS } from '../../constants'
import type { InviteCode } from '../../types'
import {
  getInviteCodeFormSchema,
  isInviteCodeExhausted,
  isInviteCodeExpired,
  isInviteCodeInactive,
  transformFormValuesToCreatePayload,
  transformFormValuesToUpdatePayload,
} from '../index'

const identityT = ((key: string) => key) as unknown as TFunction

describe('invite code form validation and helpers', () => {
  it('accepts valid custom invite code for single creation', () => {
    const schema = getInviteCodeFormSchema(identityT, { isUpdate: false })
    const result = schema.safeParse({
      code: 'VIP-2026',
      name: 'VIP Batch',
      group: 'vip',
      max_uses: 10,
      count: 1,
      expired_time: null,
    })

    expect(result.success).toBe(true)
  })

  it('rejects custom code when batch count is greater than 1', () => {
    const schema = getInviteCodeFormSchema(identityT, { isUpdate: false })
    const result = schema.safeParse({
      code: 'VIP-2026',
      name: 'VIP Batch',
      group: 'vip',
      max_uses: 0,
      count: 5,
      expired_time: null,
    })

    expect(result.success).toBe(false)
    if (!result.success) {
      expect(result.error.issues[0]?.path).toEqual(['code'])
    }
  })

  it('rejects invite code with invalid characters or short length', () => {
    const schema = getInviteCodeFormSchema(identityT, { isUpdate: false })
    expect(
      schema.safeParse({
        code: 'ab',
        name: '',
        group: 'vip',
        max_uses: 0,
        count: 1,
        expired_time: null,
      }).success
    ).toBe(false)

    expect(
      schema.safeParse({
        code: 'VIP 2026!',
        name: '',
        group: 'vip',
        max_uses: 0,
        count: 1,
        expired_time: null,
      }).success
    ).toBe(false)
  })

  it('rejects max_uses smaller than current used_count on update', () => {
    const schema = getInviteCodeFormSchema(identityT, {
      isUpdate: true,
      minMaxUses: 5,
    })
    const result = schema.safeParse({
      code: 'VIP-2026',
      name: 'VIP',
      group: 'vip',
      max_uses: 3,
      count: 1,
      expired_time: null,
    })

    expect(result.success).toBe(false)
    if (!result.success) {
      expect(result.error.issues[0]?.path).toEqual(['max_uses'])
    }
  })

  it('transforms create and update form values into API payloads', () => {
    const expires = new Date('2030-01-01T00:00:00Z')
    expect(
      transformFormValuesToCreatePayload({
        code: '  VIP-2026  ',
        name: '  VIP Label  ',
        group: 'vip',
        max_uses: 10,
        count: 1,
        expired_time: expires,
      })
    ).toEqual({
      code: 'VIP-2026',
      name: 'VIP Label',
      group: 'vip',
      max_uses: 10,
      count: 1,
      expired_time: Math.floor(expires.getTime() / 1000),
    })

    expect(
      transformFormValuesToUpdatePayload(7, {
        code: 'VIP-NEW',
        name: 'Updated',
        group: 'svip',
        max_uses: 0,
        count: 1,
        expired_time: null,
      })
    ).toEqual({
      id: 7,
      code: 'VIP-NEW',
      name: 'Updated',
      group: 'svip',
      max_uses: 0,
      expired_time: 0,
    })
  })

  it('detects expired, exhausted, and inactive invite codes', () => {
    const base: InviteCode = {
      id: 1,
      code: 'ACTIVE-1',
      name: '',
      group: 'vip',
      status: INVITE_CODE_STATUS.ENABLED,
      max_uses: 5,
      used_count: 1,
      expired_time: 0,
      created_by: 1,
      created_time: 1700000000,
      updated_time: 1700000000,
    }

    expect(isInviteCodeInactive(base)).toBe(false)
    expect(isInviteCodeExhausted({ ...base, used_count: 5 })).toBe(true)
    expect(isInviteCodeExpired({ ...base, expired_time: 1 })).toBe(true)
    expect(
      isInviteCodeInactive({ ...base, status: INVITE_CODE_STATUS.DISABLED })
    ).toBe(true)
  })
})

it('rejects usage limits outside the database integer range', () => {
  const schema = getInviteCodeFormSchema(identityT, { isUpdate: false })
  expect(
    schema.safeParse({
      code: '',
      name: '',
      group: 'vip',
      max_uses: 2147483648,
      count: 1,
      expired_time: null,
    }).success
  ).toBe(false)
})
