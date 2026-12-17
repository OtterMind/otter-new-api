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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Percent, Plus, Trash2 } from 'lucide-react'
import { useEffect, useId, useMemo, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  getDiscountModelSuggestions,
  getUserModelDiscounts,
  updateUserModelDiscounts,
} from '../../api'
import type { UserModelDiscountInput } from '../../types'

const MAX_DISCOUNT = 100

interface UserModelDiscountsDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  user: { id: number; username: string } | null
  onSuccess?: () => void
}

interface DiscountDraftRow {
  rowId: string
  model_name: string
  discount: string
  effective_from: string
  effective_to: string
  remark: string
}

function createRowId(): string {
  return `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
}

function padTwo(value: number): string {
  return String(value).padStart(2, '0')
}

function unixToDateTimeLocal(timestamp?: number): string {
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

function dateTimeLocalToUnix(value: string): number | null {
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

function formatDiscountBadge(
  raw: string,
  t: (key: string, opts?: Record<string, unknown>) => string
): { label: string; variant: 'secondary' | 'outline' | 'destructive' } | null {
  if (raw.trim() === '') return null
  const value = Number(raw)
  if (!Number.isFinite(value) || value < 0 || value > MAX_DISCOUNT) {
    return { label: t('Invalid'), variant: 'destructive' }
  }
  if (value === 0) {
    return { label: t('Free'), variant: 'secondary' }
  }
  const formatted = String(value)
  return { label: `${formatted}x`, variant: 'outline' }
}

function formatScheduleBadge(
  effectiveFromRaw: string,
  effectiveToRaw: string,
  nowUnix: number,
  t: (key: string, opts?: Record<string, unknown>) => string
): { label: string; variant: 'secondary' | 'outline' | 'destructive' } | null {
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

export function UserModelDiscountsDialog(props: UserModelDiscountsDialogProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const datalistId = useId()
  const userId = props.user?.id ?? 0
  const username = props.user?.username ?? ''

  const [draftRows, setDraftRows] = useState<DiscountDraftRow[] | null>(null)
  const [nowUnix, setNowUnix] = useState(() => Math.floor(Date.now() / 1000))
  const [newModelName, setNewModelName] = useState('')
  const [newDiscount, setNewDiscount] = useState('0.8')
  const [newEffectiveFrom, setNewEffectiveFrom] = useState('')
  const [newEffectiveTo, setNewEffectiveTo] = useState('')
  const [newRemark, setNewRemark] = useState('')
  const [validationError, setValidationError] = useState<string | null>(null)

  const discountsQuery = useQuery({
    queryKey: ['user-model-discounts', userId],
    queryFn: async () =>
      requireServerSuccess(await getUserModelDiscounts(userId)).data ?? [],
    enabled: props.open && userId > 0,
  })

  const suggestionsQuery = useQuery({
    queryKey: ['user-model-discount-suggestions'],
    queryFn: getDiscountModelSuggestions,
    enabled: props.open,
    staleTime: 5 * 60 * 1000,
  })

  const serverRows = useMemo<DiscountDraftRow[]>(
    () =>
      (discountsQuery.data ?? []).map((item) => ({
        rowId: `saved-${item.id}-${item.model_name}`,
        model_name: item.model_name,
        discount: String(item.discount),
        effective_from: unixToDateTimeLocal(item.effective_from),
        effective_to: unixToDateTimeLocal(item.effective_to),
        remark: item.remark ?? '',
      })),
    [discountsQuery.data]
  )
  const rows = draftRows ?? serverRows

  useEffect(() => {
    if (!props.open) return
    const now = Date.now()
    let next = Infinity
    for (const row of rows) {
      for (const raw of [row.effective_from, row.effective_to]) {
        const timestamp = dateTimeLocalToUnix(raw)
        if (timestamp && timestamp > nowUnix) {
          next = Math.min(next, timestamp * 1000)
        }
      }
    }
    if (!Number.isFinite(next)) return
    const timer = window.setTimeout(
      () => setNowUnix(Math.floor(Date.now() / 1000)),
      Math.min(Math.max(0, next - now), 2_147_483_647)
    )
    return () => window.clearTimeout(timer)
  }, [props.open, rows, nowUnix])

  const resetLocalState = () => {
    setDraftRows(null)
    setNewModelName('')
    setNewDiscount('0.8')
    setNewEffectiveFrom('')
    setNewEffectiveTo('')
    setNewRemark('')
    setValidationError(null)
  }

  const handleOpenChange = (nextOpen: boolean) => {
    if (saveMutation.isPending) return
    if (nextOpen) {
      setNowUnix(Math.floor(Date.now() / 1000))
    } else {
      resetLocalState()
    }
    props.onOpenChange(nextOpen)
  }

  const saveMutation = useMutation({
    mutationFn: async (items: UserModelDiscountInput[]) =>
      requireServerSuccess(await updateUserModelDiscounts(userId, items))
        .data ?? [],
    onSuccess: async () => {
      toast.success(t('Model discounts updated successfully'))
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: ['user-model-discounts', userId],
        }),
        queryClient.invalidateQueries({ queryKey: ['pricing'] }),
      ])
      resetLocalState()
      props.onOpenChange(false)
      props.onSuccess?.()
    },
    onError: (error) => {
      handleServerError(error, t('Failed to update model discounts'))
    },
  })

  const validateSingleEntry = (
    modelName: string,
    discountRaw: string,
    effectiveFromRaw: string,
    effectiveToRaw: string
  ): {
    error?: string
    parsedDiscount?: number
    trimmedModel?: string
    effectiveFrom?: number
    effectiveTo?: number
  } => {
    const trimmedModel = modelName.trim()
    if (!trimmedModel) {
      return { error: t('Model name cannot be empty') }
    }
    if (trimmedModel.includes('*')) {
      const wildcardCount = (trimmedModel.match(/\*/g) ?? []).length
      if (!trimmedModel.endsWith('*') || wildcardCount !== 1) {
        return {
          error: t(
            "Wildcard '*' is only allowed at the end of model name: {{model}}",
            { model: trimmedModel }
          ),
        }
      }
    }
    const parsedDiscount = Number(discountRaw)
    if (
      discountRaw.trim() === '' ||
      !Number.isFinite(parsedDiscount) ||
      parsedDiscount < 0 ||
      parsedDiscount > MAX_DISCOUNT
    ) {
      return {
        error: t('Discount for model {{model}} must be between 0 and {{max}}', {
          model: trimmedModel,
          max: MAX_DISCOUNT,
        }),
      }
    }
    const effectiveFrom = dateTimeLocalToUnix(effectiveFromRaw)
    const effectiveTo = dateTimeLocalToUnix(effectiveToRaw)
    if (effectiveFrom === null || effectiveTo === null) {
      return {
        error: t('Invalid effective time for model {{model}}', {
          model: trimmedModel,
        }),
      }
    }
    if (effectiveFrom > 0 && effectiveTo > 0 && effectiveTo <= effectiveFrom) {
      return {
        error: t('End time for model {{model}} must be after start time', {
          model: trimmedModel,
        }),
      }
    }
    return { parsedDiscount, trimmedModel, effectiveFrom, effectiveTo }
  }

  const handleAddRow = () => {
    if (!canEdit) return
    const result = validateSingleEntry(
      newModelName,
      newDiscount,
      newEffectiveFrom,
      newEffectiveTo
    )
    if (result.error || !result.trimmedModel) {
      setValidationError(result.error ?? t('Invalid parameters'))
      return
    }
    const duplicate = rows.some(
      (row) => row.model_name.trim() === result.trimmedModel
    )
    if (duplicate) {
      setValidationError(
        t('Duplicate model discount entry: {{model}}', {
          model: result.trimmedModel,
        })
      )
      return
    }
    setDraftRows([
      ...rows,
      {
        rowId: createRowId(),
        model_name: result.trimmedModel,
        discount: String(result.parsedDiscount ?? 1),
        effective_from: newEffectiveFrom.trim(),
        effective_to: newEffectiveTo.trim(),
        remark: newRemark.trim(),
      },
    ])
    setNewModelName('')
    setNewDiscount('0.8')
    setNewEffectiveFrom('')
    setNewEffectiveTo('')
    setNewRemark('')
    setValidationError(null)
  }

  const handleRowChange = (
    rowId: string,
    field:
      | 'model_name'
      | 'discount'
      | 'effective_from'
      | 'effective_to'
      | 'remark',
    value: string
  ) => {
    setDraftRows(
      rows.map((row) =>
        row.rowId === rowId ? { ...row, [field]: value } : row
      )
    )
    setValidationError(null)
  }

  const handleRemoveRow = (rowId: string) => {
    setDraftRows(rows.filter((row) => row.rowId !== rowId))
    setValidationError(null)
  }

  const handleSave = () => {
    if (!canEdit || draftRows === null || newModelName.trim()) return
    const seen = new Set<string>()
    const payload: UserModelDiscountInput[] = []

    for (const row of rows) {
      const result = validateSingleEntry(
        row.model_name,
        row.discount,
        row.effective_from,
        row.effective_to
      )
      if (
        result.error ||
        !result.trimmedModel ||
        result.parsedDiscount == null ||
        result.effectiveFrom == null ||
        result.effectiveTo == null
      ) {
        setValidationError(result.error ?? t('Invalid parameters'))
        return
      }
      if (seen.has(result.trimmedModel)) {
        setValidationError(
          t('Duplicate model discount entry: {{model}}', {
            model: result.trimmedModel,
          })
        )
        return
      }
      seen.add(result.trimmedModel)
      payload.push({
        model_name: result.trimmedModel,
        discount: result.parsedDiscount,
        effective_from: result.effectiveFrom,
        effective_to: result.effectiveTo,
        remark: row.remark.trim(),
      })
    }

    setValidationError(null)
    saveMutation.mutate(payload)
  }

  const canEdit =
    discountsQuery.isSuccess &&
    !discountsQuery.isFetching &&
    !saveMutation.isPending
  const suggestions = suggestionsQuery.data ?? []

  let listContent: ReactNode
  if (discountsQuery.isError) {
    listContent = <ErrorState onRetry={() => void discountsQuery.refetch()} />
  } else if (discountsQuery.isPending) {
    listContent = <LoadingState message={t('Loading...')} />
  } else if (rows.length === 0) {
    listContent = (
      <EmptyState
        icon={Percent}
        className='min-h-[180px]'
        bordered
        title={t('No model discounts configured')}
        description={t(
          'Add a model rule above to apply a custom pricing multiplier for this user.'
        )}
      />
    )
  } else {
    listContent = (
      <fieldset disabled={!canEdit} className='min-w-0 space-y-2.5'>
        {rows.map((row) => {
          const discountBadge = formatDiscountBadge(row.discount, t)
          const scheduleBadge = formatScheduleBadge(
            row.effective_from,
            row.effective_to,
            nowUnix,
            t
          )
          return (
            <div key={row.rowId} className='space-y-2 rounded-lg border p-3'>
              <div className='grid grid-cols-1 gap-2 sm:grid-cols-[minmax(0,1.4fr)_110px_minmax(0,1fr)_auto] sm:items-center'>
                <div className='flex min-w-0 items-center gap-2'>
                  <Input
                    list={datalistId}
                    aria-label={t('Model')}
                    value={row.model_name}
                    onChange={(e) =>
                      handleRowChange(row.rowId, 'model_name', e.target.value)
                    }
                    className='font-mono text-xs'
                  />
                  {discountBadge && (
                    <Badge variant={discountBadge.variant} className='shrink-0'>
                      {discountBadge.label}
                    </Badge>
                  )}
                  {scheduleBadge && (
                    <Badge variant={scheduleBadge.variant} className='shrink-0'>
                      {scheduleBadge.label}
                    </Badge>
                  )}
                </div>
                <Input
                  type='number'
                  min={0}
                  max={MAX_DISCOUNT}
                  step='0.01'
                  aria-label={t('Discount')}
                  value={row.discount}
                  onChange={(e) =>
                    handleRowChange(row.rowId, 'discount', e.target.value)
                  }
                />
                <Input
                  aria-label={t('Remark')}
                  value={row.remark}
                  placeholder={t('Optional note')}
                  onChange={(e) =>
                    handleRowChange(row.rowId, 'remark', e.target.value)
                  }
                />
                <Button
                  type='button'
                  variant='ghost'
                  size='icon-sm'
                  aria-label={t('Delete')}
                  onClick={() => handleRemoveRow(row.rowId)}
                >
                  <Trash2
                    className='text-destructive size-4'
                    aria-hidden='true'
                  />
                </Button>
              </div>
              <div className='grid grid-cols-1 gap-2 sm:grid-cols-2'>
                <div className='space-y-1'>
                  <Label
                    htmlFor={`${row.rowId}-effective-from`}
                    className='text-muted-foreground text-xs'
                  >
                    {t('Effective From')}
                  </Label>
                  <Input
                    id={`${row.rowId}-effective-from`}
                    type='datetime-local'
                    step={1}
                    aria-label={t('Effective From')}
                    value={row.effective_from}
                    onChange={(e) =>
                      handleRowChange(
                        row.rowId,
                        'effective_from',
                        e.target.value
                      )
                    }
                  />
                </div>
                <div className='space-y-1'>
                  <Label
                    htmlFor={`${row.rowId}-effective-to`}
                    className='text-muted-foreground text-xs'
                  >
                    {t('Effective To')}
                  </Label>
                  <Input
                    id={`${row.rowId}-effective-to`}
                    type='datetime-local'
                    step={1}
                    aria-label={t('Effective To')}
                    value={row.effective_to}
                    onChange={(e) =>
                      handleRowChange(row.rowId, 'effective_to', e.target.value)
                    }
                  />
                </div>
              </div>
            </div>
          )
        })}
      </fieldset>
    )
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={handleOpenChange}
      contentClassName='sm:max-w-3xl'
      title={t('Model Discounts')}
      description={t(
        'Configure model-specific discount multipliers for {{username}}. Multiplies with group ratio (e.g., 0.8 = 20% off, 0 = free, trailing * wildcard supported). Leave time fields empty for permanent discounts.',
        { username }
      )}
      bodyClassName='space-y-4'
      footer={
        <>
          <Button
            type='button'
            variant='outline'
            onClick={() => handleOpenChange(false)}
            disabled={saveMutation.isPending}
          >
            {t('Cancel')}
          </Button>
          <Button
            type='button'
            onClick={handleSave}
            disabled={
              !canEdit || draftRows === null || newModelName.trim() !== ''
            }
          >
            {saveMutation.isPending ? t('Saving...') : t('Save')}
          </Button>
        </>
      }
    >
      <datalist id={datalistId}>
        {suggestions.map((name) => (
          <option key={name} value={name} />
        ))}
      </datalist>

      <fieldset
        disabled={!canEdit}
        className='bg-muted/30 min-w-0 space-y-2.5 rounded-lg border p-3'
      >
        <div className='grid grid-cols-1 gap-2 sm:grid-cols-[minmax(0,1.4fr)_110px_minmax(0,1fr)_auto] sm:items-end'>
          <div className='space-y-1.5'>
            <Label htmlFor={`${datalistId}-new-model`}>{t('Model')}</Label>
            <Input
              id={`${datalistId}-new-model`}
              list={datalistId}
              value={newModelName}
              onChange={(e) => {
                setNewModelName(e.target.value)
                setValidationError(null)
              }}
              placeholder={t('e.g. gpt-4o or claude-*')}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault()
                  handleAddRow()
                }
              }}
            />
          </div>
          <div className='space-y-1.5'>
            <Label htmlFor={`${datalistId}-new-discount`}>
              {t('Discount')}
            </Label>
            <Input
              id={`${datalistId}-new-discount`}
              type='number'
              min={0}
              max={MAX_DISCOUNT}
              step='0.01'
              value={newDiscount}
              onChange={(e) => {
                setNewDiscount(e.target.value)
                setValidationError(null)
              }}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault()
                  handleAddRow()
                }
              }}
            />
          </div>
          <div className='space-y-1.5'>
            <Label htmlFor={`${datalistId}-new-remark`}>{t('Remark')}</Label>
            <Input
              id={`${datalistId}-new-remark`}
              value={newRemark}
              onChange={(e) => setNewRemark(e.target.value)}
              placeholder={t('Optional note')}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault()
                  handleAddRow()
                }
              }}
            />
          </div>
          <Button type='button' variant='secondary' onClick={handleAddRow}>
            <Plus className='size-4' aria-hidden='true' />
            {t('Add')}
          </Button>
        </div>

        <div className='grid grid-cols-1 gap-2 sm:grid-cols-2'>
          <div className='space-y-1'>
            <Label
              htmlFor={`${datalistId}-new-effective-from`}
              className='text-muted-foreground text-xs'
            >
              {t('Effective From')}
            </Label>
            <Input
              id={`${datalistId}-new-effective-from`}
              type='datetime-local'
              step={1}
              value={newEffectiveFrom}
              onChange={(e) => {
                setNewEffectiveFrom(e.target.value)
                setValidationError(null)
              }}
            />
          </div>
          <div className='space-y-1'>
            <Label
              htmlFor={`${datalistId}-new-effective-to`}
              className='text-muted-foreground text-xs'
            >
              {t('Effective To')}
            </Label>
            <Input
              id={`${datalistId}-new-effective-to`}
              type='datetime-local'
              step={1}
              value={newEffectiveTo}
              onChange={(e) => {
                setNewEffectiveTo(e.target.value)
                setValidationError(null)
              }}
            />
          </div>
        </div>
      </fieldset>

      {validationError && (
        <p className='text-destructive text-sm' role='alert'>
          {validationError}
        </p>
      )}

      {listContent}
    </Dialog>
  )
}
