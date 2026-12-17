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
import { INVITE_CODE_STATUS } from '../constants'
import type { InviteCode } from '../types'

export function isTimestampExpired(expiredTime: number): boolean {
  return expiredTime !== 0 && expiredTime * 1000 <= Date.now()
}

export function isInviteCodeExpired(inviteCode: InviteCode): boolean {
  return (
    inviteCode.status === INVITE_CODE_STATUS.ENABLED &&
    isTimestampExpired(inviteCode.expired_time)
  )
}

export function isInviteCodeExhausted(inviteCode: InviteCode): boolean {
  return (
    inviteCode.status === INVITE_CODE_STATUS.ENABLED &&
    inviteCode.max_uses > 0 &&
    inviteCode.used_count >= inviteCode.max_uses
  )
}

export function isInviteCodeInactive(inviteCode: InviteCode): boolean {
  return (
    inviteCode.status !== INVITE_CODE_STATUS.ENABLED ||
    isInviteCodeExpired(inviteCode) ||
    isInviteCodeExhausted(inviteCode)
  )
}
