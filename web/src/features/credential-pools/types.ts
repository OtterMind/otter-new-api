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
import type {
  CredentialPoolManageAction,
  CredentialPoolManageContext,
} from '@/features/auth/secure-verification/types'

export type CredentialPoolAction = CredentialPoolManageAction

export type CredentialPoolActionPayload = CredentialPoolManageContext

export type CredentialPoolActionErrorCode =
  | 'POOL_CONFLICT'
  | 'POOL_BLOCKED'
  | 'POOL_UNAVAILABLE'
  | 'POOL_INVALID'

export interface CredentialPoolHealth {
  scope_type: string
  state: string
  reason: string
  until_at: number
}

export interface CredentialPoolVersion {
  id: number
  version: number
  state: string
  verified_at: number
  created_at: number
  health: CredentialPoolHealth[]
}

export interface CredentialPoolSlot {
  id: number
  slot_key: string
  account_ref: string
  label: string
  weight: number
  state: string
  active_version_id: number
  rotation_ready: boolean
  versions: CredentialPoolVersion[]
}

export interface CredentialPoolChannel {
  id: number
  name: string
  models: string[]
  routing_state: string
  fixed_slot_id: number
}

export interface CredentialPool {
  id: number
  pool_key: string
  provider: string
  region: string
  scope: string
  status: string
  revision: number
  allowed_origins: string[]
  allowed_models: string[]
  channels: CredentialPoolChannel[]
  slots: CredentialPoolSlot[]
}

export interface CredentialPoolsData {
  enabled: boolean
  health_enforce: boolean
  safe_retry: boolean
  pools: CredentialPool[]
}
