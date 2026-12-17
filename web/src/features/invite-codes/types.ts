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

export const inviteCodeSchema = z.object({
  id: z.number(),
  code: z.string(),
  name: z.string(),
  group: z.string(),
  status: z.number(), // 1: enabled, 2: disabled
  max_uses: z.number(), // 0 for unlimited
  used_count: z.number(),
  expired_time: z.number(), // 0 for never expires
  created_by: z.number(),
  created_time: z.number(),
  updated_time: z.number(),
})

export type InviteCode = z.infer<typeof inviteCodeSchema>

export interface ApiResponse<T = unknown> {
  success: boolean
  message?: string
  data?: T
}

export interface GetInviteCodesParams {
  p?: number
  page_size?: number
}

export interface SearchInviteCodesParams {
  keyword?: string
  group?: string
  status?: string
  p?: number
  page_size?: number
}

export interface GetInviteCodesResponse {
  success: boolean
  message?: string
  data?: {
    items: InviteCode[]
    total: number
    page: number
    page_size: number
  }
}

export interface InviteCodeCreatePayload {
  code?: string
  name: string
  group: string
  max_uses: number
  expired_time: number
  count: number
}

export interface InviteCodeUpdatePayload {
  id: number
  code?: string
  name: string
  group: string
  status?: number
  max_uses: number
  expired_time: number
}

export type InviteCodesDialogType = 'create' | 'update' | 'delete'
