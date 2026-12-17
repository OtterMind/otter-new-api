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

import type { StatusBadgeProps } from '@/components/status-badge'

export const INVITE_CODE_STATUS = {
  ENABLED: 1,
  DISABLED: 2,
} as const

export const INVITE_CODE_STATUSES: Record<
  number,
  Pick<StatusBadgeProps, 'variant'> & {
    labelKey: string
    value: number
  }
> = {
  [INVITE_CODE_STATUS.ENABLED]: {
    labelKey: 'Enabled',
    variant: 'success',
    value: INVITE_CODE_STATUS.ENABLED,
  },
  [INVITE_CODE_STATUS.DISABLED]: {
    labelKey: 'Disabled',
    variant: 'neutral',
    value: INVITE_CODE_STATUS.DISABLED,
  },
} as const

export const INVITE_CODE_FILTER_EXPIRED = 'expired'
export const INVITE_CODE_FILTER_EXHAUSTED = 'exhausted'

export const INVITE_CODE_FILTER_VALUES = [
  String(INVITE_CODE_STATUS.ENABLED),
  String(INVITE_CODE_STATUS.DISABLED),
  INVITE_CODE_FILTER_EXPIRED,
  INVITE_CODE_FILTER_EXHAUSTED,
] as const

export function getInviteCodeStatusOptions(t: TFunction) {
  return [
    ...Object.values(INVITE_CODE_STATUSES).map((config) => ({
      label: t(config.labelKey),
      value: String(config.value),
    })),
    {
      label: t('Expired'),
      value: INVITE_CODE_FILTER_EXPIRED,
    },
    {
      label: t('Exhausted'),
      value: INVITE_CODE_FILTER_EXHAUSTED,
    },
  ]
}

export const INVITE_CODE_VALIDATION = {
  CODE_MIN_LENGTH: 4,
  CODE_MAX_LENGTH: 64,
  NAME_MAX_LENGTH: 64,
  COUNT_MIN: 1,
  COUNT_MAX: 100,
  CODE_REGEX: /^[A-Za-z0-9_-]+$/,
} as const

export const ERROR_MESSAGES = {
  LOAD_FAILED: 'Failed to load invitation codes',
  SEARCH_FAILED: 'Failed to search invitation codes',
  CREATE_FAILED: 'Failed to create invitation code',
  UPDATE_FAILED: 'Failed to update invitation code',
  DELETE_FAILED: 'Failed to delete invitation code',
  STATUS_UPDATE_FAILED: 'Failed to update invitation code status',
} as const

export const SUCCESS_MESSAGES = {
  CREATED: 'Invitation code created successfully',
  UPDATED: 'Invitation code updated successfully',
  DELETED: 'Invitation code deleted successfully',
  ENABLED: 'Invitation code enabled',
  DISABLED: 'Invitation code disabled',
} as const
