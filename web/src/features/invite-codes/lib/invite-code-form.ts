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
import { z } from 'zod'

import { INVITE_CODE_VALIDATION } from '../constants'
import type {
  InviteCode,
  InviteCodeCreatePayload,
  InviteCodeUpdatePayload,
} from '../types'

export interface InviteCodeFormValues {
  code: string
  name: string
  group: string
  max_uses: number
  count: number
  expired_time: Date | null
}

export const INVITE_CODE_FORM_DEFAULT_VALUES: InviteCodeFormValues = {
  code: '',
  name: '',
  group: 'default',
  max_uses: 0,
  count: 1,
  expired_time: null,
}

export function getInviteCodeFormSchema(
  t: TFunction,
  options: { isUpdate: boolean; minMaxUses?: number }
) {
  return z
    .object({
      code: z.string(),
      name: z
        .string()
        .max(
          INVITE_CODE_VALIDATION.NAME_MAX_LENGTH,
          t('Invitation code name cannot exceed 64 characters')
        ),
      group: z.string().min(1, t('Please select a user group')),
      max_uses: z
        .number()
        .int()
        .min(0, t('Maximum uses cannot be negative'))
        .max(2147483647, t('Invalid parameters')),
      count: z
        .number()
        .int()
        .min(
          INVITE_CODE_VALIDATION.COUNT_MIN,
          t('Invitation code count must be between 1 and 100')
        )
        .max(
          INVITE_CODE_VALIDATION.COUNT_MAX,
          t('Invitation code count must be between 1 and 100')
        ),
      expired_time: z.date().nullable(),
    })
    .superRefine((data, ctx) => {
      const trimmedCode = data.code.trim()
      if (trimmedCode !== '') {
        if (!options.isUpdate && data.count > 1) {
          ctx.addIssue({
            code: 'custom',
            path: ['code'],
            message: t(
              'Custom invitation code cannot be used when generating multiple codes'
            ),
          })
        } else if (
          trimmedCode.length < INVITE_CODE_VALIDATION.CODE_MIN_LENGTH ||
          trimmedCode.length > INVITE_CODE_VALIDATION.CODE_MAX_LENGTH
        ) {
          ctx.addIssue({
            code: 'custom',
            path: ['code'],
            message: t(
              'Invitation code length must be between 4 and 64 characters'
            ),
          })
        } else if (!INVITE_CODE_VALIDATION.CODE_REGEX.test(trimmedCode)) {
          ctx.addIssue({
            code: 'custom',
            path: ['code'],
            message: t(
              'Invitation code can only contain letters, numbers, hyphens, and underscores'
            ),
          })
        }
      }

      if (
        options.isUpdate &&
        options.minMaxUses !== undefined &&
        data.max_uses > 0 &&
        data.max_uses < options.minMaxUses
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['max_uses'],
          message: t('Maximum uses cannot be less than used count'),
        })
      }
    })
}

export function transformInviteCodeToFormDefaults(
  inviteCode: InviteCode
): InviteCodeFormValues {
  return {
    code: inviteCode.code,
    name: inviteCode.name,
    group: inviteCode.group,
    max_uses: inviteCode.max_uses,
    count: 1,
    expired_time:
      inviteCode.expired_time > 0
        ? new Date(inviteCode.expired_time * 1000)
        : null,
  }
}

export function transformFormValuesToCreatePayload(
  values: InviteCodeFormValues
): InviteCodeCreatePayload {
  const trimmedCode = values.code.trim()
  return {
    code: values.count === 1 && trimmedCode ? trimmedCode : undefined,
    name: values.name.trim(),
    group: values.group.trim(),
    max_uses: values.max_uses,
    expired_time: values.expired_time
      ? Math.floor(values.expired_time.getTime() / 1000)
      : 0,
    count: values.count,
  }
}

export function transformFormValuesToUpdatePayload(
  id: number,
  values: InviteCodeFormValues
): InviteCodeUpdatePayload {
  const trimmedCode = values.code.trim()
  return {
    id,
    code: trimmedCode || undefined,
    name: values.name.trim(),
    group: values.group.trim(),
    max_uses: values.max_uses,
    expired_time: values.expired_time
      ? Math.floor(values.expired_time.getTime() / 1000)
      : 0,
  }
}
