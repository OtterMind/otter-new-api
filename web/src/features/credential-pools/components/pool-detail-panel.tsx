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
import { Globe, Layers, Radio } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ProviderBadge } from '@/components/provider-badge'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import type {
  CredentialPool,
  CredentialPoolSlot,
  CredentialPoolVersion,
} from '../types'
import { SlotTable } from './slot-table'
import { ChannelRoutingStateBadge, PoolStatusBadge } from './status-badges'

const INITIAL_TAG_LIMIT = 8
const CHANNEL_MODEL_LIMIT = 4

interface PoolDetailPanelProps {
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

function ExpandableBadgeList(props: {
  items: string[]
  emptyLabel: string
  limit?: number
  mono?: boolean
}) {
  const { t } = useTranslation()
  const [expanded, setExpanded] = useState(false)
  const limit = props.limit ?? INITIAL_TAG_LIMIT

  if (props.items.length === 0) {
    return (
      <span className='text-muted-foreground text-xs'>{props.emptyLabel}</span>
    )
  }

  const visibleItems = expanded ? props.items : props.items.slice(0, limit)
  const remaining = props.items.length - visibleItems.length

  return (
    <div className='flex flex-wrap items-center gap-1.5'>
      {visibleItems.map((item) => (
        <Badge
          key={item}
          variant='secondary'
          className={
            props.mono
              ? 'max-w-[260px] truncate font-mono font-normal'
              : 'max-w-[220px] truncate font-normal'
          }
          title={item}
        >
          <span className='truncate'>{item}</span>
        </Badge>
      ))}
      {remaining > 0 ? (
        <Button
          type='button'
          variant='ghost'
          size='xs'
          onClick={() => setExpanded(true)}
        >
          {t('+{{count}} more', { count: remaining })}
        </Button>
      ) : null}
      {expanded && props.items.length > limit ? (
        <Button
          type='button'
          variant='ghost'
          size='xs'
          onClick={() => setExpanded(false)}
        >
          {t('Show less')}
        </Button>
      ) : null}
    </div>
  )
}

export function PoolDetailPanel(props: PoolDetailPanelProps) {
  const { t, i18n } = useTranslation()
  const intlLocale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const slotKeyById = new Map<number, string>(
    props.pool.slots.map((slot) => [slot.id, slot.slot_key || `#${slot.id}`])
  )

  return (
    <div className='space-y-4'>
      <Card size='sm'>
        <CardHeader className='border-b pb-3'>
          <div className='flex flex-wrap items-start justify-between gap-2'>
            <div className='min-w-0 space-y-1'>
              <div className='flex flex-wrap items-center gap-2'>
                <CardTitle
                  className='min-w-0 truncate font-mono text-base'
                  title={props.pool.pool_key}
                >
                  {props.pool.pool_key || `#${props.pool.id}`}
                </CardTitle>
                <PoolStatusBadge status={props.pool.status} />
                <Badge variant='outline' className='font-mono tabular-nums'>
                  {t('rev {{revision}}', { revision: props.pool.revision })}
                </Badge>
              </div>
              <CardDescription className='flex flex-wrap items-center gap-x-3 gap-y-1 text-xs'>
                {props.pool.provider ? (
                  <ProviderBadge
                    iconKey={props.pool.provider}
                    label={props.pool.provider}
                  />
                ) : null}
                <span>
                  {t('Region: {{region}}', {
                    region: props.pool.region || '-',
                  })}
                </span>
                <span>
                  {t('Scope: {{scope}}', {
                    scope: props.pool.scope || '-',
                  })}
                </span>
              </CardDescription>
            </div>
          </div>
        </CardHeader>

        <CardContent className='grid grid-cols-1 gap-3 sm:grid-cols-2'>
          <div className='space-y-1.5'>
            <div className='text-muted-foreground flex items-center gap-1.5 text-xs font-medium'>
              <Globe className='size-3.5' aria-hidden='true' />
              <span>{t('Allowed origins')}</span>
            </div>
            <ExpandableBadgeList
              items={props.pool.allowed_origins}
              emptyLabel={t('None configured')}
              mono
            />
          </div>

          <div className='space-y-1.5'>
            <div className='text-muted-foreground flex items-center gap-1.5 text-xs font-medium'>
              <Layers className='size-3.5' aria-hidden='true' />
              <span>{t('Allowed models')}</span>
            </div>
            <ExpandableBadgeList
              items={props.pool.allowed_models}
              emptyLabel={t('All provider models')}
              mono
            />
          </div>
        </CardContent>
      </Card>

      <Card size='sm'>
        <CardHeader className='border-b pb-3'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <div>
              <CardTitle>{t('Credential slots')}</CardTitle>
              <CardDescription className='text-xs'>
                {t(
                  'Rotate promotes a server-staged secret without exposing secret material. All changes require security verification.'
                )}
              </CardDescription>
            </div>
            <Badge variant='secondary' className='tabular-nums'>
              {t('{{count}} slots', {
                count: props.pool.slots.length,
              })}
            </Badge>
          </div>
        </CardHeader>
        <CardContent>
          <SlotTable
            pool={props.pool}
            featureEnabled={props.featureEnabled}
            isActionPending={props.isActionPending}
            onRequestSlotAction={props.onRequestSlotAction}
            onRequestWeightEdit={props.onRequestWeightEdit}
            onRequestVersionAction={props.onRequestVersionAction}
          />
        </CardContent>
      </Card>

      <Card size='sm'>
        <CardHeader className='border-b pb-3'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <div className='flex items-center gap-2'>
              <Radio
                className='text-muted-foreground size-4'
                aria-hidden='true'
              />
              <CardTitle>{t('Bound channels')}</CardTitle>
            </div>
            <Badge variant='secondary' className='tabular-nums'>
              {formatNumber(props.pool.channels.length, intlLocale)}
            </Badge>
          </div>
        </CardHeader>
        <CardContent>
          {props.pool.channels.length === 0 ? (
            <EmptyState
              icon={Radio}
              className='min-h-[140px]'
              title={t('No channels bound')}
              description={t(
                'No channels currently reference this credential pool.'
              )}
            />
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t('Channel')}</TableHead>
                  <TableHead>{t('Routing state')}</TableHead>
                  <TableHead>{t('Slot binding')}</TableHead>
                  <TableHead>{t('Models')}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {props.pool.channels.map((channel) => {
                  const fixedSlotLabel =
                    channel.fixed_slot_id > 0
                      ? (slotKeyById.get(channel.fixed_slot_id) ??
                        `#${channel.fixed_slot_id}`)
                      : null

                  return (
                    <TableRow key={channel.id}>
                      <TableCell className='max-w-[220px]'>
                        <div className='min-w-0'>
                          <span
                            className='block truncate font-medium'
                            title={channel.name || `#${channel.id}`}
                          >
                            {channel.name || `#${channel.id}`}
                          </span>
                          <span
                            data-table-text='secondary'
                            className='text-muted-foreground font-mono'
                          >
                            {`#${channel.id}`}
                          </span>
                        </div>
                      </TableCell>
                      <TableCell>
                        <ChannelRoutingStateBadge
                          state={channel.routing_state}
                        />
                      </TableCell>
                      <TableCell>
                        {fixedSlotLabel ? (
                          <Badge
                            variant='outline'
                            className='max-w-[180px] truncate font-mono'
                            title={fixedSlotLabel}
                          >
                            {t('Fixed: {{slot}}', { slot: fixedSlotLabel })}
                          </Badge>
                        ) : (
                          <Badge variant='secondary'>{t('Auto')}</Badge>
                        )}
                      </TableCell>
                      <TableCell className='whitespace-normal'>
                        <ExpandableBadgeList
                          items={channel.models}
                          emptyLabel='-'
                          limit={CHANNEL_MODEL_LIMIT}
                          mono
                        />
                      </TableCell>
                    </TableRow>
                  )
                })}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>
    </div>
  )
}
