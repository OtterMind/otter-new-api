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
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'

import type { GroupModelDiscount } from '../../types'
import {
  type BadgeDescriptor,
  type DiscountDraftRow,
  type TranslateFn,
  formatDiscountBadge,
  formatScheduleBadge,
  dateTimeLocalToUnix,
  unixToDateTimeLocal,
} from './discount-fields'

function isWindowActiveAt(
  fromUnix: number | null,
  toUnix: number | null,
  nowUnix: number
): boolean {
  if (fromUnix === null || toUnix === null) return false
  if (fromUnix > 0 && toUnix > 0 && toUnix <= fromUnix) return false
  if (fromUnix > 0 && nowUnix < fromUnix) return false
  if (toUnix > 0 && nowUnix >= toUnix) return false
  return true
}

function patternCoversRule(
  personalPattern: string,
  groupPattern: string
): boolean {
  const personal = personalPattern.trim()
  const group = groupPattern.trim()
  if (!personal || !group) return false
  if (personal === group) return true
  if (!personal.endsWith('*')) return false
  const prefix = personal.slice(0, -1)
  if (group.endsWith('*')) {
    return group.slice(0, -1).startsWith(prefix)
  }
  return group.startsWith(prefix)
}

function patternPartiallyOverrides(
  personalPattern: string,
  groupPattern: string
): boolean {
  const personal = personalPattern.trim()
  const group = groupPattern.trim()
  if (!personal || !group || !group.endsWith('*')) return false
  if (patternCoversRule(personal, group)) return false
  const groupPrefix = group.slice(0, -1)
  if (personal.endsWith('*')) {
    return personal.slice(0, -1).startsWith(groupPrefix)
  }
  return personal.startsWith(groupPrefix)
}

function getInheritedRuleStatus(
  groupRule: GroupModelDiscount,
  personalRows: DiscountDraftRow[],
  nowUnix: number,
  t: TranslateFn
): {
  badge: BadgeDescriptor | null
  detail: string | null
  hasExactPersonalRule: boolean
} {
  const trimmedGroupModel = groupRule.model_name.trim()
  const hasExactPersonalRule = personalRows.some(
    (row) => row.model_name.trim() === trimmedGroupModel
  )
  const coveringRows = personalRows.filter((row) =>
    patternCoversRule(row.model_name, trimmedGroupModel)
  )
  const activeCoveringRow = coveringRows
    .sort((a, b) => {
      const left = a.model_name.trim()
      const right = b.model_name.trim()
      if (left === trimmedGroupModel) return -1
      if (right === trimmedGroupModel) return 1
      return right.length - left.length
    })
    .find((row) =>
      isWindowActiveAt(
        dateTimeLocalToUnix(row.effective_from),
        dateTimeLocalToUnix(row.effective_to),
        nowUnix
      )
    )
  const groupRuleActive = isWindowActiveAt(
    groupRule.effective_from || 0,
    groupRule.effective_to || 0,
    nowUnix
  )

  if (!groupRuleActive) {
    return { badge: null, detail: null, hasExactPersonalRule }
  }
  if (activeCoveringRow) {
    const parsedPersonal = Number(activeCoveringRow.discount)
    let detail: string | null = null
    if (
      activeCoveringRow.discount.trim() !== '' &&
      Number.isFinite(parsedPersonal)
    ) {
      if (parsedPersonal === 0) {
        detail = t('Personal override: Free')
      } else if (parsedPersonal === 1) {
        detail = t('Personal override: 1x (full price)')
      } else {
        detail = t('Personal override: {{discount}}x', {
          discount: String(parsedPersonal),
        })
      }
    }
    return {
      badge: { label: t('Overridden'), variant: 'outline' },
      detail,
      hasExactPersonalRule,
    }
  }

  if (coveringRows.length > 0) {
    return {
      badge: { label: t('Fallback active'), variant: 'secondary' },
      detail: t('Personal rule is inactive; group discount applies'),
      hasExactPersonalRule,
    }
  }

  const partialActive = personalRows.some(
    (row) =>
      patternPartiallyOverrides(row.model_name, trimmedGroupModel) &&
      isWindowActiveAt(
        dateTimeLocalToUnix(row.effective_from),
        dateTimeLocalToUnix(row.effective_to),
        nowUnix
      )
  )
  if (partialActive) {
    return {
      badge: { label: t('Partially overridden'), variant: 'outline' },
      detail: t('Matching personal rules take precedence'),
      hasExactPersonalRule,
    }
  }

  return {
    badge: { label: t('Inherited'), variant: 'secondary' },
    detail: null,
    hasExactPersonalRule,
  }
}

interface InheritedGroupDiscountsSectionProps {
  groupName: string
  rules: GroupModelDiscount[]
  isLoading: boolean
  isError: boolean
  personalRows: DiscountDraftRow[]
  nowUnix: number
  canEdit: boolean
  onOverrideModel: (modelName: string) => void
}

export function InheritedGroupDiscountsSection(
  props: InheritedGroupDiscountsSectionProps
) {
  const { t } = useTranslation()

  if (props.isLoading) {
    return (
      <p className='text-muted-foreground text-xs'>
        {t('Loading inherited discounts for group {{group}}...', {
          group: props.groupName,
        })}
      </p>
    )
  }

  if (props.isError) {
    return (
      <p className='text-muted-foreground text-xs'>
        {t('Unable to load inherited discounts for group {{group}}.', {
          group: props.groupName,
        })}
      </p>
    )
  }

  if (props.rules.length === 0) {
    return (
      <div className='bg-muted/20 text-muted-foreground rounded-lg border px-3 py-2 text-xs'>
        {t('Account group: {{group}} · No group model discounts configured.', {
          group: props.groupName,
        })}
      </div>
    )
  }

  return (
    <section
      aria-label={t('Inherited Group Discounts')}
      className='bg-muted/20 space-y-2.5 rounded-lg border p-3'
    >
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='flex items-center gap-2'>
          <h3 className='text-sm font-medium'>
            {t('Inherited Group Discounts')}
          </h3>
          <Badge variant='outline' className='font-mono text-xs'>
            {props.groupName}
          </Badge>
        </div>
        <span className='text-muted-foreground text-xs'>
          {t('Read-only · not saved as personal rules')}
        </span>
      </div>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Applied automatically when no active personal rule matches. Personal rules take precedence (set 1 to restore full price).'
        )}
      </p>
      <div className='space-y-2'>
        {props.rules.map((rule) => {
          const discountBadge = formatDiscountBadge(String(rule.discount), 1, t)
          const scheduleBadge = formatScheduleBadge(
            unixToDateTimeLocal(rule.effective_from),
            unixToDateTimeLocal(rule.effective_to),
            props.nowUnix,
            t
          )
          const overrideStatus = getInheritedRuleStatus(
            rule,
            props.personalRows,
            props.nowUnix,
            t
          )

          return (
            <div
              key={rule.model_name}
              className='bg-background flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-2'
            >
              <div className='min-w-0 space-y-1'>
                <div className='flex flex-wrap items-center gap-1.5'>
                  <span className='font-mono text-xs font-medium break-all'>
                    {rule.model_name}
                  </span>
                  {discountBadge && (
                    <Badge variant={discountBadge.variant}>
                      {discountBadge.label}
                    </Badge>
                  )}
                  {scheduleBadge && (
                    <Badge variant={scheduleBadge.variant}>
                      {scheduleBadge.label}
                    </Badge>
                  )}
                  {overrideStatus.badge && (
                    <Badge variant={overrideStatus.badge.variant}>
                      {overrideStatus.badge.label}
                    </Badge>
                  )}
                </div>
                {(overrideStatus.detail || rule.remark) && (
                  <p className='text-muted-foreground text-xs'>
                    {[overrideStatus.detail, rule.remark]
                      .filter(Boolean)
                      .join(' · ')}
                  </p>
                )}
              </div>
              {!overrideStatus.hasExactPersonalRule && (
                <Button
                  type='button'
                  variant='ghost'
                  size='sm'
                  disabled={!props.canEdit}
                  onClick={() => props.onOverrideModel(rule.model_name)}
                >
                  {t('Override')}
                </Button>
              )}
            </div>
          )
        })}
      </div>
    </section>
  )
}
