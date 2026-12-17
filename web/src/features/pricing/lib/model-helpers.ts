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
import { EXCLUDED_GROUPS, FILTER_ALL, QUOTA_TYPE_VALUES } from '../constants'
import type { PricingModel } from '../types'

// ----------------------------------------------------------------------------
// Model Helper Utilities
// ----------------------------------------------------------------------------

/**
 * Get available groups for a model
 */
export function getAvailableGroups(
  model: PricingModel,
  usableGroup: Record<string, { desc: string; ratio: number }>
): string[] {
  const modelEnableGroups = Array.isArray(model.enable_groups)
    ? model.enable_groups
    : []

  return Object.keys(usableGroup)
    .filter((g) => !EXCLUDED_GROUPS.includes(g))
    .filter((g) => modelEnableGroups.includes(g))
}

/**
 * Read a configured group ratio while preserving valid zero ratios.
 */
export function getConfiguredGroupRatio(
  groupRatio: Record<string, number>,
  group: string
): number {
  const ratio = groupRatio[group]
  return typeof ratio === 'number' && Number.isFinite(ratio) ? ratio : 1
}

/**
 * Read a model's effective discount multiplier while preserving valid zero discounts.
 */
export function getUserModelDiscount(model: PricingModel): number {
  const discount = model.user_model_discount
  return typeof discount === 'number' &&
    Number.isFinite(discount) &&
    discount >= 0
    ? discount
    : 1
}

/**
 * Format the discount source badge label for a model when an effective
 * user or group discount is configured.
 */
export function getModelDiscountBadgeLabel(
  model: Pick<PricingModel, 'user_model_discount' | 'model_discount_source'>,
  t: (key: string, opts?: Record<string, unknown>) => string
): string | null {
  const discount = model.user_model_discount
  if (
    typeof discount !== 'number' ||
    !Number.isFinite(discount) ||
    discount < 0
  ) {
    return null
  }
  if (model.model_discount_source === 'group') {
    if (discount === 0) return t('Group Free')
    return t('Group {{discount}}x', { discount: String(discount) })
  }
  if (discount === 0) return t('Exclusive Free')
  return t('Exclusive {{discount}}x', { discount: String(discount) })
}

/**
 * Resolve the effective ratio (group ratio * per-user model discount) used by
 * model square summary prices.
 *
 * When no specific group is selected, the model square shows the best price
 * available to the viewer. When a group filter is active, it shows that
 * group's price instead.
 */
export function getDisplayGroupRatio(
  model: PricingModel,
  selectedGroup?: string
): number {
  const modelEnableGroups = Array.isArray(model.enable_groups)
    ? model.enable_groups
    : []
  const groupRatio = model.group_ratio || {}
  const userModelDiscount = getUserModelDiscount(model)

  if (
    selectedGroup &&
    selectedGroup !== FILTER_ALL &&
    modelEnableGroups.includes(selectedGroup)
  ) {
    return (
      getConfiguredGroupRatio(groupRatio, selectedGroup) * userModelDiscount
    )
  }

  if (modelEnableGroups.length === 0) {
    return userModelDiscount
  }

  let minRatio = Number.POSITIVE_INFINITY

  for (const group of modelEnableGroups) {
    const ratio = groupRatio[group]
    if (
      typeof ratio === 'number' &&
      Number.isFinite(ratio) &&
      ratio < minRatio
    ) {
      minRatio = ratio
    }
  }

  const baseGroupRatio = minRatio === Number.POSITIVE_INFINITY ? 1 : minRatio
  return baseGroupRatio * userModelDiscount
}

/**
 * Replace model placeholder in endpoint path
 */
export function replaceModelInPath(path: string, modelName: string): string {
  return path.replaceAll('{model}', modelName)
}

/**
 * Check if model is token-based pricing
 */
export function isTokenBasedModel(model: PricingModel): boolean {
  return model.quota_type === QUOTA_TYPE_VALUES.TOKEN
}
