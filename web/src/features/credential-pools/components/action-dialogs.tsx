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
import { AlertTriangle, ShieldCheck } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

import {
  getActiveVersion,
  parseSlotWeight,
  WEIGHT_MAX,
  WEIGHT_MIN,
} from '../lib/pool-helpers'
import type {
  CredentialPool,
  CredentialPoolAction,
  CredentialPoolSlot,
  CredentialPoolVersion,
} from '../types'

export interface PendingConfirmAction {
  action: Exclude<CredentialPoolAction, 'weight'>
  pool: CredentialPool
  slot: CredentialPoolSlot
  version?: CredentialPoolVersion
}

interface ActionConfirmDialogProps {
  pending: PendingConfirmAction | null
  isLoading: boolean
  onClose: () => void
  onConfirm: (pending: PendingConfirmAction) => void
}

export function ActionConfirmDialog(props: ActionConfirmDialogProps) {
  const { t } = useTranslation()
  const pending = props.pending
  if (!pending) return null

  const activeVersion = pending.version ?? getActiveVersion(pending.slot)
  const pinnedChannels = pending.pool.channels.filter(
    (channel) => channel.fixed_slot_id === pending.slot.id
  )

  let title = ''
  let confirmText = ''
  let impact = ''
  let destructive = false

  switch (pending.action) {
    case 'rotate':
      title = t('Rotate slot credential')
      confirmText = t('Rotate credential')
      impact = t(
        'Promotes the server-staged secret as the new active version for this slot and transitions the previous active version to draining. No secret material is entered or shown in the browser.'
      )
      break
    case 'drain':
      title = t('Drain credential slot')
      confirmText = t('Drain slot')
      impact = t(
        'Stops routing new requests to this slot while existing bound tasks finish. You can resume this slot later.'
      )
      destructive = true
      break
    case 'resume':
      title = t('Resume credential slot')
      confirmText = t('Resume slot')
      impact = t(
        'Returns this draining slot to active request routing according to its configured weight.'
      )
      break
    case 'verify':
      title = t('Verify credential version')
      confirmText = t('Run verification')
      impact = t(
        'Runs server-side verification against this credential version and updates its verification timestamp.'
      )
      break
    case 'retire':
      title = t('Retire credential version')
      confirmText = t('Retire version')
      impact = t(
        'Permanently retires this draining version so it can no longer serve requests or bound tasks. The server rejects retirement if active blockers remain.'
      )
      destructive = true
      break
  }

  return (
    <ConfirmDialog
      open={Boolean(pending)}
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={title}
      desc={impact}
      confirmText={confirmText}
      destructive={destructive}
      isLoading={props.isLoading}
      handleConfirm={() => props.onConfirm(pending)}
    >
      <div className='space-y-3 text-xs'>
        <dl className='bg-muted/40 grid grid-cols-2 gap-x-4 gap-y-2 rounded-lg border p-3'>
          <div>
            <dt className='text-muted-foreground'>{t('Pool')}</dt>
            <dd
              className='truncate font-mono font-medium'
              title={pending.pool.pool_key}
            >
              {pending.pool.pool_key}
            </dd>
          </div>
          <div>
            <dt className='text-muted-foreground'>{t('Revision')}</dt>
            <dd className='font-mono font-medium tabular-nums'>
              {t('rev {{revision}}', { revision: pending.pool.revision })}
            </dd>
          </div>
          <div>
            <dt className='text-muted-foreground'>{t('Slot')}</dt>
            <dd
              className='truncate font-mono font-medium'
              title={pending.slot.slot_key}
            >
              {pending.slot.slot_key}
            </dd>
          </div>
          <div>
            <dt className='text-muted-foreground'>{t('Target version')}</dt>
            <dd className='font-mono font-medium'>
              {activeVersion ? `v${activeVersion.version}` : '-'}
            </dd>
          </div>
        </dl>

        {pending.action === 'drain' && pinnedChannels.length > 0 ? (
          <Alert variant='destructive'>
            <AlertTriangle aria-hidden='true' />
            <AlertTitle>{t('Fixed-slot channel impact')}</AlertTitle>
            <AlertDescription>
              {t(
                '{{count}} bound channel(s) are pinned to this slot ({{channels}}). Draining stops new traffic to this fixed slot.',
                {
                  count: pinnedChannels.length,
                  channels: pinnedChannels
                    .map((channel) => channel.name || `#${channel.id}`)
                    .join(', '),
                }
              )}
            </AlertDescription>
          </Alert>
        ) : null}

        <div className='text-muted-foreground flex items-center gap-1.5'>
          <ShieldCheck className='size-3.5 shrink-0' aria-hidden='true' />
          <span>
            {t(
              'Security verification is required before applying this action.'
            )}
          </span>
        </div>
      </div>
    </ConfirmDialog>
  )
}

export interface WeightEditTarget {
  pool: CredentialPool
  slot: CredentialPoolSlot
}

interface EditWeightDialogProps {
  target: WeightEditTarget | null
  isLoading: boolean
  onClose: () => void
  onSubmit: (target: WeightEditTarget, weight: number) => void
}

function EditWeightDialogBody(props: {
  target: WeightEditTarget
  isLoading: boolean
  onClose: () => void
  onSubmit: (target: WeightEditTarget, weight: number) => void
}) {
  const { t } = useTranslation()
  const [rawWeight, setRawWeight] = useState(
    String(props.target.slot.weight || WEIGHT_MIN)
  )

  const parsedWeight = parseSlotWeight(rawWeight)
  const isInvalid = parsedWeight === null
  const isUnchanged = parsedWeight === props.target.slot.weight

  const handleSubmit = (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (parsedWeight === null || props.isLoading) return
    props.onSubmit(props.target, parsedWeight)
  }

  return (
    <form onSubmit={handleSubmit} className='space-y-4'>
      <dl className='bg-muted/40 grid grid-cols-2 gap-x-4 gap-y-2 rounded-lg border p-3 text-xs'>
        <div>
          <dt className='text-muted-foreground'>{t('Pool')}</dt>
          <dd
            className='truncate font-mono font-medium'
            title={props.target.pool.pool_key}
          >
            {props.target.pool.pool_key}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>{t('Slot')}</dt>
          <dd
            className='truncate font-mono font-medium'
            title={props.target.slot.slot_key}
          >
            {props.target.slot.slot_key}
          </dd>
        </div>
      </dl>

      <div className='space-y-2'>
        <Label htmlFor='credential-pool-slot-weight'>
          {t('Weight ({{min}}-{{max}})', {
            min: WEIGHT_MIN,
            max: WEIGHT_MAX,
          })}
        </Label>
        <Input
          id='credential-pool-slot-weight'
          type='number'
          inputMode='numeric'
          min={WEIGHT_MIN}
          max={WEIGHT_MAX}
          step={1}
          value={rawWeight}
          aria-invalid={isInvalid}
          onChange={(event) => setRawWeight(event.target.value)}
          disabled={props.isLoading}
        />
        {isInvalid ? (
          <p className='text-destructive text-xs' role='alert'>
            {t('Weight must be a whole number between 1 and 100.')}
          </p>
        ) : (
          <p className='text-muted-foreground text-xs'>
            {t(
              'Security verification is required before saving the updated weight.'
            )}
          </p>
        )}
      </div>

      <div className='flex justify-end gap-2 pt-1'>
        <Button
          type='button'
          variant='outline'
          onClick={props.onClose}
          disabled={props.isLoading}
        >
          {t('Cancel')}
        </Button>
        <Button
          type='submit'
          disabled={isInvalid || isUnchanged || props.isLoading}
        >
          {t('Save weight')}
        </Button>
      </div>
    </form>
  )
}

export function EditWeightDialog(props: EditWeightDialogProps) {
  const { t } = useTranslation()
  const target = props.target
  if (!target) return null

  return (
    <Dialog
      open={Boolean(target)}
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={t('Edit slot weight')}
      description={t(
        'Adjust routing weight for active slot selection. Higher weights receive a larger share of new requests.'
      )}
      contentClassName='sm:max-w-md'
    >
      <EditWeightDialogBody
        key={`${target.pool.id}-${target.slot.id}-${target.slot.weight}`}
        target={target}
        isLoading={props.isLoading}
        onClose={props.onClose}
        onSubmit={props.onSubmit}
      />
    </Dialog>
  )
}
