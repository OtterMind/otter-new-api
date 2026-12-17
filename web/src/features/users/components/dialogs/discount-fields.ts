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
export interface DiscountDraftRow {
  rowId: string
  model_name: string
  discount: string
  effective_from: string
  effective_to: string
  remark: string
}

export type TranslateFn = (
  key: string,
  opts?: Record<string, unknown>
) => string
export type BadgeDescriptor = {
  label: string
  variant: 'secondary' | 'outline' | 'destructive'
}

export function createRowId(): string {
  return `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
}

function padTwo(value: number): string {
  return String(value).padStart(2, '0')
}

export function unixToDateTimeLocal(timestamp?: number): string {
  if (!timestamp || !Number.isFinite(timestamp) || timestamp <= 0) {
    return ''
  }
  const date = new Date(timestamp * 1000)
  if (Number.isNaN(date.getTime())) {
    return ''
  }
  const year = date.getFullYear()
  const month = padTwo(date.getMonth() + 1)
  const day = padTwo(date.getDate())
  const hours = padTwo(date.getHours())
  const minutes = padTwo(date.getMinutes())
  return `${year}-${month}-${day}T${hours}:${minutes}:${padTwo(date.getSeconds())}`
}

export function dateTimeLocalToUnix(value: string): number | null {
  const trimmed = value.trim()
  if (!trimmed) {
    return 0
  }
  const parsedMs = new Date(trimmed).getTime()
  if (!Number.isFinite(parsedMs) || parsedMs <= 0) {
    return null
  }
  return Math.floor(parsedMs / 1000)
}

export function formatDiscountBadge(
  raw: string,
  maxDiscount: number,
  t: TranslateFn
): BadgeDescriptor | null {
  if (raw.trim() === '') return null
  const value = Number(raw)
  if (!Number.isFinite(value) || value < 0 || value > maxDiscount) {
    return { label: t('Invalid'), variant: 'destructive' }
  }
  if (value === 0) {
    return { label: t('Free'), variant: 'secondary' }
  }
  return { label: `${String(value)}x`, variant: 'outline' }
}

export function formatScheduleBadge(
  effectiveFromRaw: string,
  effectiveToRaw: string,
  nowUnix: number,
  t: TranslateFn
): BadgeDescriptor | null {
  const fromUnix = dateTimeLocalToUnix(effectiveFromRaw)
  const toUnix = dateTimeLocalToUnix(effectiveToRaw)
  if (fromUnix === null || toUnix === null) {
    return { label: t('Invalid time'), variant: 'destructive' }
  }
  if (fromUnix === 0 && toUnix === 0) {
    return null
  }
  if (fromUnix > 0 && toUnix > 0 && toUnix <= fromUnix) {
    return { label: t('Invalid time'), variant: 'destructive' }
  }
  if (fromUnix > 0 && nowUnix < fromUnix) {
    return { label: t('Scheduled'), variant: 'outline' }
  }
  if (toUnix > 0 && nowUnix >= toUnix) {
    return { label: t('Expired'), variant: 'destructive' }
  }
  return { label: t('Active'), variant: 'secondary' }
}
