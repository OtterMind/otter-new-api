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
import {
  ChevronDown,
  ChevronUp,
  PauseCircle,
  Pencil,
  PlayCircle,
  RefreshCw,
} from 'lucide-react'
import { Fragment, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { useMediaQuery } from '@/hooks'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import {
  getActiveVersion,
  getSlotActionAvailability,
  summarizeSlotHealth,
} from '../lib/pool-helpers'
import type {
  CredentialPool,
  CredentialPoolSlot,
  CredentialPoolVersion,
} from '../types'
import { ActionButtonWithReason } from './action-button'
import { HealthSummaryBadge, SlotStateBadge } from './status-badges'
import { VersionHistoryPanel } from './version-history-panel'

interface SlotTableProps {
  pool: CredentialPool
  featureEnabled: boolean
  isActionPending: boolean
  onRequestSlotAction: (
    action: 'rotate' | 'drain' | 'resume',
    slot: CredentialPoolSlot
  ) => void
  onRequestWeightEdit: (slot: CredentialPoolSlot) => void
  onRequestVersionAction: (
    action: 'verify' | 'retire',
    slot: CredentialPoolSlot,
    version: CredentialPoolVersion
  ) => void
}

function getPinnedChannelCount(pool: CredentialPool, slotId: number): number {
  return pool.channels.filter((channel) => channel.fixed_slot_id === slotId)
    .length
}

function SlotTrafficActionButton(props: {
  pool: CredentialPool
  slot: CredentialPoolSlot
  featureEnabled: boolean
  isActionPending: boolean
  onRequestSlotAction: (
    action: 'rotate' | 'drain' | 'resume',
    slot: CredentialPoolSlot
  ) => void
}) {
  const { t } = useTranslation()
  const isDraining = props.slot.state === 'draining'
  const action = isDraining ? 'resume' : 'drain'
  const availability = getSlotActionAvailability(
    action,
    props.slot,
    props.featureEnabled,
    t
  )

  if (
    action === 'drain' &&
    availability.allowed &&
    props.pool.channels.some(
      (ch) =>
        ch.fixed_slot_id === props.slot.id && ch.routing_state === 'active'
    )
  ) {
    availability.allowed = false
    availability.reason = t('An active channel is pinned to this slot.')
  }

  if (isDraining) {
    return (
      <ActionButtonWithReason
        availability={availability}
        busy={props.isActionPending}
        variant='outline'
        size='xs'
        ariaLabel={t('Resume slot {{slot}}', { slot: props.slot.slot_key })}
        onClick={() => props.onRequestSlotAction('resume', props.slot)}
      >
        <PlayCircle className='size-3.5' aria-hidden='true' />
        {t('Resume')}
      </ActionButtonWithReason>
    )
  }

  return (
    <ActionButtonWithReason
      availability={availability}
      busy={props.isActionPending}
      variant='outline'
      size='xs'
      ariaLabel={t('Drain slot {{slot}}', { slot: props.slot.slot_key })}
      onClick={() => props.onRequestSlotAction('drain', props.slot)}
    >
      <PauseCircle className='size-3.5' aria-hidden='true' />
      {t('Drain')}
    </ActionButtonWithReason>
  )
}

export function SlotTable(props: SlotTableProps) {
  const { t, i18n } = useTranslation()
  const intlLocale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const isMobile = useMediaQuery('(max-width: 767px)')
  const [expandedSlotIds, setExpandedSlotIds] = useState<
    Record<number, boolean>
  >({})

  const toggleExpanded = (slotId: number) => {
    setExpandedSlotIds((prev) => ({ ...prev, [slotId]: !prev[slotId] }))
  }

  if (props.pool.slots.length === 0) {
    return (
      <EmptyState
        className='min-h-[180px]'
        title={t('No slots in this pool')}
        description={t('No credential slots are registered under this pool.')}
      />
    )
  }

  if (isMobile) {
    return (
      <div className='space-y-3'>
        {props.pool.slots.map((slot) => {
          const activeVersion = getActiveVersion(slot)
          const healthSummary = summarizeSlotHealth(slot)
          const rotateAvailability = getSlotActionAvailability(
            'rotate',
            slot,
            props.featureEnabled,
            t
          )
          const weightAvailability = getSlotActionAvailability(
            'weight',
            slot,
            props.featureEnabled,
            t
          )
          const pinnedCount = getPinnedChannelCount(props.pool, slot.id)
          const isExpanded = Boolean(expandedSlotIds[slot.id])

          return (
            <div
              key={slot.id}
              className='bg-background space-y-3 rounded-lg border p-3'
            >
              <div className='flex items-start justify-between gap-2'>
                <div className='min-w-0'>
                  <div className='flex flex-wrap items-center gap-1.5'>
                    <span
                      className='truncate font-mono text-sm font-semibold'
                      title={slot.slot_key}
                    >
                      {slot.slot_key || `#${slot.id}`}
                    </span>
                    {pinnedCount > 0 ? (
                      <Badge
                        variant='outline'
                        className='h-4 px-1.5 text-[11px]'
                      >
                        {t('Pinned ({{count}})', { count: pinnedCount })}
                      </Badge>
                    ) : null}
                  </div>
                  {slot.label || slot.account_ref ? (
                    <p
                      className='text-muted-foreground truncate text-xs'
                      title={[slot.label, slot.account_ref]
                        .filter(Boolean)
                        .join(' · ')}
                    >
                      {[slot.label, slot.account_ref]
                        .filter(Boolean)
                        .join(' · ')}
                    </p>
                  ) : null}
                </div>
                <SlotStateBadge state={slot.state} className='shrink-0' />
              </div>

              <div className='grid grid-cols-3 gap-2 text-xs'>
                <div className='space-y-0.5'>
                  <span className='text-muted-foreground block'>
                    {t('Health')}
                  </span>
                  <HealthSummaryBadge summary={healthSummary} />
                </div>
                <div className='space-y-0.5'>
                  <span className='text-muted-foreground block'>
                    {t('Weight')}
                  </span>
                  <span className='font-mono font-medium tabular-nums'>
                    {formatNumber(slot.weight, intlLocale)}
                  </span>
                </div>
                <div className='space-y-0.5'>
                  <span className='text-muted-foreground block'>
                    {t('Current version')}
                  </span>
                  <div className='flex flex-wrap items-center gap-1'>
                    <span className='font-mono font-medium'>
                      {activeVersion ? `v${activeVersion.version}` : '-'}
                    </span>
                    {slot.rotation_ready ? (
                      <Badge
                        variant='outline'
                        className='h-4 border-emerald-500/40 bg-emerald-500/10 px-1.5 text-[10px] text-emerald-700 dark:text-emerald-300'
                      >
                        {t('Rotation ready')}
                      </Badge>
                    ) : null}
                  </div>
                </div>
              </div>

              <div className='flex flex-wrap items-center gap-1.5 border-t pt-2.5'>
                <ActionButtonWithReason
                  availability={rotateAvailability}
                  busy={props.isActionPending}
                  variant='outline'
                  size='xs'
                  ariaLabel={t('Rotate slot {{slot}}', {
                    slot: slot.slot_key,
                  })}
                  onClick={() => props.onRequestSlotAction('rotate', slot)}
                >
                  <RefreshCw className='size-3.5' aria-hidden='true' />
                  {t('Rotate')}
                </ActionButtonWithReason>

                <SlotTrafficActionButton
                  pool={props.pool}
                  slot={slot}
                  featureEnabled={props.featureEnabled}
                  isActionPending={props.isActionPending}
                  onRequestSlotAction={props.onRequestSlotAction}
                />

                <ActionButtonWithReason
                  availability={weightAvailability}
                  busy={props.isActionPending}
                  variant='outline'
                  size='xs'
                  ariaLabel={t('Edit weight for slot {{slot}}', {
                    slot: slot.slot_key,
                  })}
                  onClick={() => props.onRequestWeightEdit(slot)}
                >
                  <Pencil className='size-3' aria-hidden='true' />
                  {t('Weight')}
                </ActionButtonWithReason>

                <Button
                  type='button'
                  variant='ghost'
                  size='xs'
                  className='ml-auto'
                  aria-expanded={isExpanded}
                  aria-label={t('Toggle versions for slot {{slot}}', {
                    slot: slot.slot_key,
                  })}
                  onClick={() => toggleExpanded(slot.id)}
                >
                  {t('Versions ({{count}})', { count: slot.versions.length })}
                  {isExpanded ? (
                    <ChevronUp className='size-3.5' aria-hidden='true' />
                  ) : (
                    <ChevronDown className='size-3.5' aria-hidden='true' />
                  )}
                </Button>
              </div>

              {isExpanded ? (
                <div className='border-t pt-2.5'>
                  <VersionHistoryPanel
                    slot={slot}
                    featureEnabled={props.featureEnabled}
                    isActionPending={props.isActionPending}
                    onRequestVersionAction={props.onRequestVersionAction}
                  />
                </div>
              ) : null}
            </div>
          )
        })}
      </div>
    )
  }

  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>{t('Slot')}</TableHead>
          <TableHead>{t('Status')}</TableHead>
          <TableHead>{t('Health')}</TableHead>
          <TableHead>{t('Weight')}</TableHead>
          <TableHead>{t('Current version')}</TableHead>
          <TableHead className='text-right'>{t('Actions')}</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {props.pool.slots.map((slot) => {
          const activeVersion = getActiveVersion(slot)
          const healthSummary = summarizeSlotHealth(slot)
          const rotateAvailability = getSlotActionAvailability(
            'rotate',
            slot,
            props.featureEnabled,
            t
          )
          const weightAvailability = getSlotActionAvailability(
            'weight',
            slot,
            props.featureEnabled,
            t
          )
          const pinnedCount = getPinnedChannelCount(props.pool, slot.id)
          const isExpanded = Boolean(expandedSlotIds[slot.id])

          return (
            <Fragment key={slot.id}>
              <TableRow>
                <TableCell className='max-w-[220px]'>
                  <div className='min-w-0 space-y-0.5'>
                    <div className='flex items-center gap-1.5'>
                      <span
                        className='truncate font-mono text-sm font-medium'
                        title={slot.slot_key}
                      >
                        {slot.slot_key || `#${slot.id}`}
                      </span>
                      {pinnedCount > 0 ? (
                        <Badge
                          variant='outline'
                          className='h-4 shrink-0 px-1.5 text-[11px] font-normal'
                        >
                          {t('Pinned ({{count}})', { count: pinnedCount })}
                        </Badge>
                      ) : null}
                    </div>
                    {slot.label || slot.account_ref ? (
                      <div
                        data-table-text='secondary'
                        className='text-muted-foreground flex items-center gap-1.5 truncate'
                        title={[slot.label, slot.account_ref]
                          .filter(Boolean)
                          .join(' · ')}
                      >
                        <span className='truncate'>
                          {[slot.label, slot.account_ref]
                            .filter(Boolean)
                            .join(' · ')}
                        </span>
                      </div>
                    ) : null}
                  </div>
                </TableCell>

                <TableCell>
                  <SlotStateBadge state={slot.state} />
                </TableCell>

                <TableCell>
                  <HealthSummaryBadge summary={healthSummary} />
                </TableCell>

                <TableCell>
                  <div className='inline-flex items-center gap-1.5'>
                    <span className='font-mono tabular-nums'>
                      {formatNumber(slot.weight, intlLocale)}
                    </span>
                    <ActionButtonWithReason
                      availability={weightAvailability}
                      busy={props.isActionPending}
                      variant='ghost'
                      size='icon-xs'
                      ariaLabel={t('Edit weight for slot {{slot}}', {
                        slot: slot.slot_key,
                      })}
                      onClick={() => props.onRequestWeightEdit(slot)}
                    >
                      <Pencil className='size-3' aria-hidden='true' />
                    </ActionButtonWithReason>
                  </div>
                </TableCell>

                <TableCell>
                  <div className='flex flex-wrap items-center gap-1.5'>
                    <span className='font-mono text-xs'>
                      {activeVersion ? `v${activeVersion.version}` : '-'}
                    </span>
                    {slot.rotation_ready ? (
                      <Badge
                        variant='outline'
                        className='border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
                      >
                        {t('Rotation ready')}
                      </Badge>
                    ) : null}
                  </div>
                </TableCell>

                <TableCell className='text-right'>
                  <div className='inline-flex flex-wrap items-center justify-end gap-1.5'>
                    <ActionButtonWithReason
                      availability={rotateAvailability}
                      busy={props.isActionPending}
                      variant='outline'
                      size='xs'
                      ariaLabel={t('Rotate slot {{slot}}', {
                        slot: slot.slot_key,
                      })}
                      onClick={() => props.onRequestSlotAction('rotate', slot)}
                    >
                      <RefreshCw className='size-3.5' aria-hidden='true' />
                      {t('Rotate')}
                    </ActionButtonWithReason>

                    <SlotTrafficActionButton
                      pool={props.pool}
                      slot={slot}
                      featureEnabled={props.featureEnabled}
                      isActionPending={props.isActionPending}
                      onRequestSlotAction={props.onRequestSlotAction}
                    />

                    <Button
                      type='button'
                      variant='ghost'
                      size='xs'
                      aria-expanded={isExpanded}
                      aria-label={t('Toggle versions for slot {{slot}}', {
                        slot: slot.slot_key,
                      })}
                      onClick={() => toggleExpanded(slot.id)}
                    >
                      {t('Versions ({{count}})', {
                        count: slot.versions.length,
                      })}
                      {isExpanded ? (
                        <ChevronUp className='size-3.5' aria-hidden='true' />
                      ) : (
                        <ChevronDown className='size-3.5' aria-hidden='true' />
                      )}
                    </Button>
                  </div>
                </TableCell>
              </TableRow>

              {isExpanded ? (
                <TableRow className='bg-muted/25 hover:bg-muted/25'>
                  <TableCell colSpan={6} className='p-3 whitespace-normal'>
                    <VersionHistoryPanel
                      slot={slot}
                      featureEnabled={props.featureEnabled}
                      isActionPending={props.isActionPending}
                      onRequestVersionAction={props.onRequestVersionAction}
                    />
                  </TableCell>
                </TableRow>
              ) : null}
            </Fragment>
          )
        })}
      </TableBody>
    </Table>
  )
}
